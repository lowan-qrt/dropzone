// drop.go (repository) : accès aux drops en base (requêtes SQL).

package repository

import (
	"context"
	"database/sql"
	"errors" // pour errors.Is (reconnaître sql.ErrNoRows)
	"fmt"
	"time"

	"dropzone/internal/model"
)

// ---------------------------------------------------------------------------
// 1. L'INTERFACE : le contrat (liste des opérations), sans aucun code.
//    Le service dépend de cette interface, jamais de SQLite directement.
// ---------------------------------------------------------------------------

// DropRepository décrit l'accès aux drops en base.
type DropRepository interface {
	// List renvoie les drops, du plus récent au plus ancien.
	// ctx : contexte de la requête (annulation). Liste vide, jamais nil, s'il n'y a rien.
	List(ctx context.Context) ([]model.Drop, error)
	// GetByID renvoie le drop d'identifiant id.
	// Renvoie ErrNotFound si aucun drop ne porte cet id.
	GetByID(ctx context.Context, id int64) (model.Drop, error)
}

// ---------------------------------------------------------------------------
// 2. LA STRUCTURE : l'implémentation SQLite du contrat.
//    Elle ne contient que la connexion à la base.
// ---------------------------------------------------------------------------

// SQLiteDropRepository implémente DropRepository avec une base SQLite.
type SQLiteDropRepository struct {
	db *sql.DB // connexion à la base, ouverte au démarrage
}

// Vérification à la compilation : la structure respecte bien l'interface.
var _ DropRepository = (*SQLiteDropRepository)(nil)

// ---------------------------------------------------------------------------
// 3. LE CONSTRUCTEUR : la fonction qui crée la structure.
//    Appelé une seule fois, au démarrage, dans main().
// ---------------------------------------------------------------------------

// NewSQLiteDropRepository crée un repository branché sur la connexion donnée.
//
// # Paramètres
//
//   - db : connexion ouverte par database.Open (partagée, jamais fermée ici)
func NewSQLiteDropRepository(db *sql.DB) *SQLiteDropRepository {
	return &SQLiteDropRepository{db: db}
}

// ---------------------------------------------------------------------------
// 4. LES MÉTHODES : les opérations du contrat, avec le vrai SQL.
//    Le récepteur (r *SQLiteDropRepository) les attache à la structure.
// ---------------------------------------------------------------------------

// List renvoie les drops, du plus récent au plus ancien.
//
// # Paramètres
//
//   - ctx : contexte de la requête ; si le client se déconnecte, la requête SQL est annulée
//
// # Retour
//
// Les drops (liste vide, jamais nil, s'il n'y en a aucun),
// ou une erreur si la lecture ou la conversion des dates échoue.
func (r *SQLiteDropRepository) List(ctx context.Context) ([]model.Drop, error) {
	// 5.1 Envoi de la requête SQL.
	// QueryContext sert aux SELECT (on attend des lignes) ; ctx permet d'annuler
	// la requête si le client coupe la connexion HTTP.
	rows, err := r.db.QueryContext(ctx, `
        SELECT id, product, description, price, stock, opens_at, closes_at, seller_id
        FROM drops
        ORDER BY opens_at DESC`) // DESC : du plus récent au plus ancien
	if err != nil {
		// %w enveloppe l'erreur d'origine pour ne pas la perdre
		return nil, fmt.Errorf("lecture des drops : %w", err)
	}
	// defer : exécuté à la sortie de la fonction, quoi qu'il arrive.
	// Les lignes gardent une connexion ouverte : il faut toujours les fermer.
	defer rows.Close()

	// 5.2 Lecture des lignes.
	// Liste de résultats : vide (et non nil) pour renvoyer [] en JSON, pas null.
	drops := []model.Drop{}

	// On avance ligne par ligne jusqu'à la dernière.
	for rows.Next() {
		var d model.Drop             // le drop en cours de lecture
		var opensAt, closesAt string // dates lues en texte, converties à l'étape suivante

		if err := rows.Scan(&d.ID, &d.Product, &d.Description, &d.Price, &d.Stock, &opensAt, &closesAt, &d.SellerID); err != nil {
			return nil, fmt.Errorf("lecture d'un drop : %w", err)
		}

		// ▼ 1. conversion de opensAt  → d.OpensAt
		d.OpensAt, err = time.Parse(time.RFC3339, opensAt)
		if err != nil {
			return nil, fmt.Errorf("date d'ouverture invalide : %w", err)
		}
		// ▼ 2. conversion de closesAt → d.ClosesAt
		d.ClosesAt, err = time.Parse(time.RFC3339, closesAt)
		if err != nil {
			return nil, fmt.Errorf("date de fermeture invalide : %w", err)
		}
		// ▼ 3. ajout de d à drops
		drops = append(drops, d)
	}

	// 5.4 La boucle a pu s'arrêter sur une erreur de lecture : on la vérifie.
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lecture des drops : %w", err)
	}

	return drops, nil
}

// GetByID renvoie le drop d'identifiant id.
//
// # Paramètres
//
//   - ctx : contexte de la requête ; si le client se déconnecte, la requête SQL est annulée
//   - id  : identifiant du drop recherché
//
// # Retour
//
// Le drop trouvé, ErrNotFound s'il n'existe pas,
// ou une autre erreur si la lecture ou la conversion des dates échoue.
func (r *SQLiteDropRepository) GetByID(ctx context.Context, id int64) (model.Drop, error) {
	var d model.Drop             // le drop à remplir
	var opensAt, closesAt string // dates lues en texte, converties ensuite (comme dans List)

	// QueryRowContext : on attend UNE seule ligne. Le ? est remplacé par id,
	// ce qui protège contre l'injection SQL (on ne colle jamais id dans le texte).
	err := r.db.QueryRowContext(ctx, `
SELECT id, product, description, price, stock, opens_at, closes_at, seller_id
FROM drops
WHERE id = ?`, id,
	).Scan(&d.ID, &d.Product, &d.Description, &d.Price, &d.Stock, &opensAt, &closesAt, &d.SellerID)

	// Aucune ligne : on traduit l'erreur SQL en erreur commune ErrNotFound (→ 404 dans le handler).
	if errors.Is(err, sql.ErrNoRows) {
		return model.Drop{}, ErrNotFound
	}
	if err != nil {
		return model.Drop{}, fmt.Errorf("lecture du drop %d : %w", id, err)
	}

	// Conversion des dates texte → time.Time, comme dans List.
	if d.OpensAt, err = time.Parse(time.RFC3339, opensAt); err != nil {
		return model.Drop{}, fmt.Errorf("date d'ouverture invalide : %w", err)
	}
	if d.ClosesAt, err = time.Parse(time.RFC3339, closesAt); err != nil {
		return model.Drop{}, fmt.Errorf("date de fermeture invalide : %w", err)
	}

	return d, nil
}
