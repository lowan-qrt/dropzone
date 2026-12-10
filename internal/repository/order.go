// order.go (repository) : accès aux commandes en base (réservation sans survente).

package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"dropzone/internal/model"
)

// ---------------------------------------------------------------------------
// 0. LES ERREURS : les cas d'échec prévus de la réservation.
//    Le service les reconnaît avec errors.Is et choisit le code HTTP (404 ou 409).
// ---------------------------------------------------------------------------

// Erreurs métier de la réservation, une par règle du sujet.
var (
	ErrDropNotFound   = errors.New("drop introuvable")                        // aucun drop avec cet identifiant
	ErrNotOpenYet     = errors.New("drop pas encore ouvert")                  // règle 3 : avant l'heure d'ouverture
	ErrDropClosed     = errors.New("vente terminée")                          // après l'heure de fermeture
	ErrSoldOut        = errors.New("plus de paire disponible")                // règle 1 : jamais de survente
	ErrAlreadyOrdered = errors.New("cet acheteur a déjà une commande active") // règle 2 : une paire par acheteur
)

// ---------------------------------------------------------------------------
// 1. L'INTERFACE : le contrat (liste des opérations), sans aucun code.
//    Le service dépend de cette interface, jamais de SQLite directement.
// ---------------------------------------------------------------------------

// OrderRepository décrit l'accès aux commandes en base.
type OrderRepository interface {
	// Reserve réserve une paire du drop pour l'acheteur, en une seule transaction :
	// vérifier le drop, compter les commandes actives, puis insérer la commande.
	//
	// # Paramètres
	//
	//   - ctx     : contexte de la requête ; si le client se déconnecte, la requête SQL est annulée
	//   - dropID  : identifiant du drop commandé
	//   - buyerID : identifiant de l'acheteur (vient du jeton, jamais du corps de la requête)
	//   - now     : l'heure de la réservation, passée en paramètre pour que les tests choisissent l'heure
	//
	// # Retour
	//
	// La commande créée (statut reserved), ou l'une des erreurs ErrDropNotFound,
	// ErrNotOpenYet, ErrDropClosed, ErrSoldOut, ErrAlreadyOrdered.
	Reserve(ctx context.Context, dropID, buyerID int64, now time.Time) (model.Order, error)

	// CountActive renvoie le nombre de commandes qui occupent une paire du drop
	// (reserved, payment_pending, paid). Le stock restant se calcule ainsi :
	// stock du drop moins ce nombre. Utilisé par les drops pour leur statut.
	//
	// # Paramètres
	//
	//   - ctx    : contexte de la requête (annulation)
	//   - dropID : identifiant du drop
	//
	// # Retour
	//
	// Le nombre de commandes actives (0 si le drop n'a aucune commande ou n'existe pas).
	CountActive(ctx context.Context, dropID int64) (int, error)

	// GetByID renvoie la commande d'identifiant id.
	//
	// # Paramètres
	//
	//   - ctx : contexte de la requête (annulation)
	//   - id  : identifiant de la commande
	//
	// # Retour
	//
	// La commande, ou ErrNotFound si elle n'existe pas.
	GetByID(ctx context.Context, id int64) (model.Order, error)

	// UpdateStatus passe la commande du statut « from » au statut « to », SEULEMENT si elle
	// est encore à « from » au moment de la modification (une seule requête conditionnelle).
	//
	// # Paramètres
	//
	//   - ctx  : contexte de la requête (annulation)
	//   - id   : identifiant de la commande
	//   - from : statut que la commande doit avoir pour être modifiée
	//   - to   : nouveau statut
	//
	// # Retour
	//
	// true si la commande a été modifiée ; false si son statut avait déjà changé
	// (annulée, payée ou expirée par quelqu'un d'autre entre-temps) ; ou une erreur.
	UpdateStatus(ctx context.Context, id int64, from, to model.OrderStatus) (bool, error)
}

// ---------------------------------------------------------------------------
// 2. LA STRUCTURE : l'implémentation SQLite du contrat.
//    Elle ne contient que la connexion à la base.
// ---------------------------------------------------------------------------

// SQLiteOrderRepository implémente OrderRepository avec une base SQLite.
type SQLiteOrderRepository struct {
	db *sql.DB // connexion à la base, ouverte au démarrage
}

// Vérification à la compilation : la structure respecte bien l'interface.
var _ OrderRepository = (*SQLiteOrderRepository)(nil)

// ---------------------------------------------------------------------------
// 3. LE CONSTRUCTEUR : la fonction qui crée la structure.
//    Appelé une seule fois, au démarrage, dans main().
// ---------------------------------------------------------------------------

// NewSQLiteOrderRepository crée un repository branché sur la connexion donnée.
//
// # Paramètres
//
//   - db : connexion ouverte par database.Open (partagée, jamais fermée ici)
func NewSQLiteOrderRepository(db *sql.DB) *SQLiteOrderRepository {
	return &SQLiteOrderRepository{db: db}
}

// ---------------------------------------------------------------------------
// 4. LES MÉTHODES : les opérations du contrat, avec le vrai SQL.
//    Le récepteur (r *SQLiteOrderRepository) les attache à la structure.
// ---------------------------------------------------------------------------

// Reserve réserve une paire du drop pour l'acheteur, en une seule transaction.
//
// Pourquoi une transaction : vérifier le stock puis insérer la commande sont deux
// opérations. Sans transaction, deux acheteurs pourraient voir « il reste 1 paire »
// en même temps, puis insérer tous les deux : c'est la survente.
//
// # Paramètres
//
//   - ctx     : contexte de la requête ; si le client se déconnecte, la requête SQL est annulée
//   - dropID  : identifiant du drop commandé
//   - buyerID : identifiant de l'acheteur
//   - now     : heure de la réservation (paramètre, pour que les tests choisissent l'heure)
//
// # Retour
//
// La commande créée (statut reserved), ou l'une des erreurs ErrDropNotFound,
// ErrNotOpenYet, ErrDropClosed, ErrSoldOut, ErrAlreadyOrdered.
func (r *SQLiteOrderRepository) Reserve(ctx context.Context, dropID, buyerID int64, now time.Time) (model.Order, error) {
	// 4.1 Ouverture de la transaction : tout ce qui suit réussit en bloc, ou est annulé.
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Order{}, fmt.Errorf("ouverture de la transaction : %w", err)
	}
	// Rollback annule tout si on sort avant le Commit (erreur, return anticipé).
	// Après un Commit réussi, il est sans effet : on peut donc toujours le différer.
	defer tx.Rollback()

	// 4.2 Lecture du drop : son stock et ses heures d'ouverture et de fermeture.
	// QueryRowContext sert aux requêtes qui renvoient UNE seule ligne ; Scan copie
	// ensuite chaque colonne dans une variable (on donne leur adresse avec &).
	// Le ? est remplacé par dropID : jamais de valeur collée dans le texte SQL.
	var stock int
	var opensAtText, closesAtText string // en base, les dates sont du texte (RFC3339)
	err = tx.QueryRowContext(ctx,
		`SELECT stock, opens_at, closes_at FROM drops WHERE id = ?`, dropID,
	).Scan(&stock, &opensAtText, &closesAtText)
	if errors.Is(err, sql.ErrNoRows) {
		// Aucune ligne trouvée : ce drop n'existe pas.
		return model.Order{}, ErrDropNotFound
	}
	if err != nil {
		return model.Order{}, fmt.Errorf("lecture du drop : %w", err)
	}

	// 4.3 Conversion du texte en vraies dates (time.Time) pour pouvoir les comparer.
	// := est permis ici même si err existe déjà : opensAt et closesAt sont nouvelles.
	opensAt, err := time.Parse(time.RFC3339, opensAtText)
	if err != nil {
		return model.Order{}, fmt.Errorf("date d'ouverture invalide : %w", err)
	}
	closesAt, err := time.Parse(time.RFC3339, closesAtText)
	if err != nil {
		return model.Order{}, fmt.Errorf("date de fermeture invalide : %w", err)
	}

	// 4.4 Règles d'heure (règle 3 du sujet). Before signifie « est avant ».
	if now.Before(opensAt) {
		return model.Order{}, ErrNotOpenYet
	}
	if !now.Before(closesAt) { // la vente est finie dès que now est égal ou postérieur à closesAt
		return model.Order{}, ErrDropClosed
	}

	// 4.5 Comptage des commandes actives du drop : celles qui occupent une paire.
	// Les commandes expired, cancelled et payment_failed ont rendu leur paire,
	// donc elles ne comptent pas. La liste est la même que celle de l'index unique
	// de database.go. Le stock restant n'est jamais stocké : il se calcule (stock - actives).
	var active int
	err = tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM orders WHERE drop_id = ? AND status IN ('reserved', 'payment_pending', 'paid')`, dropID,
	).Scan(&active)
	if err != nil {
		return model.Order{}, fmt.Errorf("comptage des commandes actives : %w", err)
	}

	// Règle 1 du sujet : jamais de survente. S'il n'y a plus de place, on s'arrête là.
	if active >= stock {
		return model.Order{}, ErrSoldOut
	}

	// 4.6 Insertion de la commande avec le statut reserved.
	// ExecContext sert aux requêtes qui ne renvoient pas de lignes (INSERT, UPDATE, DELETE).
	// La date est écrite en UTC et en RFC3339 : en base ce sont des textes comparés lettre
	// par lettre, donc mélanger les fuseaux fausserait les comparaisons (expiration, B6).
	reservedAt := now.UTC()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO orders (drop_id, buyer_id, status, reserved_at) VALUES (?, ?, ?, ?)`,
		dropID, buyerID, model.StatusReserved, reservedAt.Format(time.RFC3339),
	)
	if err != nil {
		// Règle 2 du sujet : l'index unique partiel de database.go refuse une 2e commande
		// active du même acheteur sur ce drop. Le message d'erreur de SQLite contient « UNIQUE ».
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.Order{}, ErrAlreadyOrdered
		}
		return model.Order{}, fmt.Errorf("insertion de la commande : %w", err)
	}

	// 4.7 Identifiant attribué par la base à la ligne qu'on vient d'insérer (AUTOINCREMENT).
	id, err := res.LastInsertId()
	if err != nil {
		return model.Order{}, fmt.Errorf("lecture de l'identifiant de la commande : %w", err)
	}

	// 4.8 Validation de la transaction : à partir d'ici, la réservation est définitive.
	if err := tx.Commit(); err != nil {
		return model.Order{}, fmt.Errorf("validation de la transaction : %w", err)
	}

	// 4.9 On renvoie la commande telle qu'elle vient d'être enregistrée (sans la relire en base).
	return model.Order{ID: id, DropID: dropID, BuyerID: buyerID, Status: model.StatusReserved, ReservedAt: reservedAt, PaidAt: nil}, nil
}

// CountActive renvoie le nombre de commandes qui occupent une paire du drop.
//
// Ici on interroge db directement (pas de transaction) : c'est une simple lecture,
// sans écriture derrière. Contrairement à Reserve, personne n'enchaîne un INSERT après.
//
// # Paramètres
//
//   - ctx    : contexte de la requête (annulation)
//   - dropID : identifiant du drop
//
// # Retour
//
// Le nombre de commandes reserved, payment_pending ou paid, ou une erreur.
func (r *SQLiteOrderRepository) CountActive(ctx context.Context, dropID int64) (int, error) {
	// COUNT(*) renvoie toujours une ligne (0 s'il n'y a rien) : pas d'ErrNoRows à gérer.
	var n int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM orders WHERE drop_id = ? AND status IN ('reserved', 'payment_pending', 'paid')`, dropID,
	).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("comptage des commandes actives : %w", err)
	}
	return n, nil
}

// ExpireOlderThan passe à « expired » les réservations non payées créées avant cutoff.
// Chaque commande expirée rend sa paire au stock, puisque expired n'est pas un statut actif.
//
// Tout se fait en UNE requête conditionnelle : on ne lit pas d'abord les commandes pour
// les modifier ensuite, car une commande pourrait être payée ou annulée entre les deux.
//
// # Paramètres
//
//   - ctx    : contexte de la requête (annulation)
//   - cutoff : date limite ; une réservation créée AVANT cette date a dépassé sa durée de vie
//
// # Retour
//
// Le nombre de commandes passées à expired, ou une erreur.
func (r *SQLiteOrderRepository) ExpireOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	// Seules les commandes encore « reserved » expirent : une commande en cours de paiement
	// ou payée ne doit jamais être touchée. Les dates sont du texte UTC (RFC3339) :
	// les comparer lettre par lettre revient à les comparer dans le temps.
	res, err := r.db.ExecContext(ctx,
		`UPDATE orders SET status = 'expired' WHERE status = 'reserved' AND reserved_at < ?`,
		cutoff.UTC().Format(time.RFC3339),
	)
	if err != nil {
		return 0, fmt.Errorf("expiration des réservations : %w", err)
	}
	// RowsAffected donne le nombre de lignes réellement modifiées par la requête.
	return res.RowsAffected()
}

// GetByID renvoie la commande d'identifiant id.
//
// # Paramètres
//
//   - ctx : contexte de la requête (annulation)
//   - id  : identifiant de la commande
//
// # Retour
//
// La commande, ou ErrNotFound si elle n'existe pas.
func (r *SQLiteOrderRepository) GetByID(ctx context.Context, id int64) (model.Order, error) {
	var order model.Order
	// En base, le statut et les dates sont du texte. paid_at peut valoir NULL (commande pas
	// encore payée) : sql.NullString le représente, avec Valid = false quand la base contient NULL.
	var statut, reservedAtTexte string
	var paidAtTexte sql.NullString

	err := r.db.QueryRowContext(ctx,
		`SELECT id, drop_id, buyer_id, status, reserved_at, paid_at FROM orders WHERE id = ?`, id,
	).Scan(&order.ID, &order.DropID, &order.BuyerID, &statut, &reservedAtTexte, &paidAtTexte)
	if errors.Is(err, sql.ErrNoRows) {
		// Aucune ligne : cette commande n'existe pas.
		return model.Order{}, ErrNotFound
	}
	if err != nil {
		return model.Order{}, fmt.Errorf("lecture de la commande : %w", err)
	}

	// Conversion : le texte de la base devient un OrderStatus.
	order.Status = model.OrderStatus(statut)

	order.ReservedAt, err = time.Parse(time.RFC3339, reservedAtTexte)
	if err != nil {
		return model.Order{}, fmt.Errorf("date de réservation invalide : %w", err)
	}

	// Tant que la commande n'est pas payée, paid_at vaut NULL : PaidAt reste alors nil.
	if paidAtTexte.Valid {
		paidAt, err := time.Parse(time.RFC3339, paidAtTexte.String)
		if err != nil {
			return model.Order{}, fmt.Errorf("date de paiement invalide : %w", err)
		}
		order.PaidAt = &paidAt // le champ est un *time.Time : il attend l'ADRESSE de paidAt
	}

	return order, nil
}

// UpdateStatus passe la commande du statut « from » au statut « to », seulement si elle
// est encore à « from ».
//
// Une seule requête conditionnelle, jamais « lire puis écrire » : entre les deux, une autre
// goroutine (expiration, paiement, autre annulation) pourrait changer le statut, et on
// écraserait son travail. Le « AND status = ? » laisse passer UN SEUL des appels concurrents.
//
// # Paramètres
//
//   - ctx  : contexte de la requête (annulation)
//   - id   : identifiant de la commande
//   - from : statut que la commande doit avoir pour être modifiée
//   - to   : nouveau statut
//
// # Retour
//
// true si la commande a été modifiée, false si son statut avait déjà changé, ou une erreur.
func (r *SQLiteOrderRepository) UpdateStatus(ctx context.Context, id int64, from, to model.OrderStatus) (bool, error) {
	// Les ? sont remplis dans l'ordre : nouveau statut, identifiant, ancien statut.
	res, err := r.db.ExecContext(ctx,
		`UPDATE orders SET status = ? WHERE id = ? AND status = ?`,
		to, id, from,
	)
	if err != nil {
		return false, fmt.Errorf("changement de statut : %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("lecture du nombre de lignes modifiées : %w", err)
	}

	// 1 ligne modifiée : on a gagné. 0 : le statut avait déjà changé avant nous.
	return n == 1, nil
}

// MarkPaid passe la commande de payment_pending à paid et enregistre la date du paiement,
// seulement si elle est encore à payment_pending (même technique conditionnelle que
// UpdateStatus). Appelée par les workers de paiement.
//
// # Paramètres
//
//   - ctx    : contexte de la requête (annulation)
//   - id     : identifiant de la commande
//   - paidAt : date du paiement (convertie en UTC, comme reserved_at)
//
// # Retour
//
// true si la commande a été payée, false si son statut avait déjà changé, ou une erreur.
func (r *SQLiteOrderRepository) MarkPaid(ctx context.Context, id int64, paidAt time.Time) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE orders SET status = 'paid', paid_at = ? WHERE id = ? AND status = 'payment_pending'`,
		paidAt.UTC().Format(time.RFC3339), id,
	)
	if err != nil {
		return false, fmt.Errorf("enregistrement du paiement : %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("lecture du nombre de lignes modifiées : %w", err)
	}
	return n == 1, nil
}
