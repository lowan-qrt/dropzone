// order_test.go (repository) : tests de la réservation d'une paire (règles 1, 2 et 3 du sujet).

package repository

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"dropzone/internal/model"
)

// Heures du drop de test : il ouvre le 1er juin 2026 à 10h et ferme le lendemain à 10h.
// Chaque test choisit « now » lui-même : c'est la raison pour laquelle Reserve
// reçoit l'heure en paramètre au lieu d'appeler time.Now().
var (
	ouverture      = time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fermeture      = time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)
	pendantLaVente = ouverture.Add(time.Hour)
)

// seedDrop prépare la base du test : un vendeur (id 1), trois acheteurs (id 2, 3 et 4)
// et un drop (id 1) de « stock » paires. Les clés étrangères imposent ces lignes avant
// toute commande. L'ordre des INSERT donne les identifiants 1, 2, 3, 4 (AUTOINCREMENT).
func seedDrop(t *testing.T, db *sql.DB, stock int) {
	t.Helper()

	utilisateurs := []string{
		`INSERT INTO users (email, password_hash, role) VALUES ('vendeur@test.fr', 'hash', 'seller')`,
		`INSERT INTO users (email, password_hash, role) VALUES ('acheteur1@test.fr', 'hash', 'buyer')`,
		`INSERT INTO users (email, password_hash, role) VALUES ('acheteur2@test.fr', 'hash', 'buyer')`,
		`INSERT INTO users (email, password_hash, role) VALUES ('acheteur3@test.fr', 'hash', 'buyer')`,
	}
	for _, q := range utilisateurs {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("préparation des utilisateurs : %v", err)
		}
	}

	// Ici le stock et les dates varient : on les passe avec des ? plutôt que dans le texte.
	_, err := db.Exec(
		`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
		 VALUES ('Sneakers', 10000, ?, ?, ?, 1)`,
		stock, ouverture.Format(time.RFC3339), fermeture.Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("préparation du drop : %v", err)
	}
}

// TestReserve_Succes vérifie qu'une réservation valide renvoie une commande « reserved ».
func TestReserve_Succes(t *testing.T) {
	db := newTestDB(t)
	seedDrop(t, db, 2)
	repo := NewSQLiteOrderRepository(db)

	// Acheteur 2 réserve une paire du drop 1, en pleine vente.
	order, err := repo.Reserve(context.Background(), 1, 2, pendantLaVente)
	if err != nil {
		t.Fatalf("Reserve a renvoyé une erreur : %v", err)
	}

	// L'identifiant vient de la base : il vaut au moins 1.
	if order.ID == 0 {
		t.Error("la commande n'a pas d'identifiant")
	}
	if order.Status != model.StatusReserved {
		t.Errorf("statut : %q attendu, %q obtenu", model.StatusReserved, order.Status)
	}
	if order.DropID != 1 || order.BuyerID != 2 {
		t.Errorf("drop/acheteur incorrects : %d / %d", order.DropID, order.BuyerID)
	}
}

// TestReserve_Refus vérifie, cas par cas, que chaque règle refuse avec la bonne erreur.
// C'est un test « en table » : une liste de cas, parcourue par une seule boucle.
func TestReserve_Refus(t *testing.T) {
	cas := []struct {
		nom         string
		stock       int   // stock du drop de test
		dropID      int64 // drop visé (999 n'existe pas)
		acheteur    int64 // acheteur qui tente de réserver
		now         time.Time
		dejaReserve []int64 // acheteurs ayant déjà réservé avant la tentative
		attendu     error
	}{
		{"drop inexistant", 1, 999, 2, pendantLaVente, nil, ErrDropNotFound},
		{"pas encore ouvert", 1, 1, 2, ouverture.Add(-time.Hour), nil, ErrNotOpenYet},
		{"vente terminée", 1, 1, 2, fermeture.Add(time.Hour), nil, ErrDropClosed},
		// Cas limite : à l'heure pile de fermeture, la vente est déjà finie.
		{"à l'heure pile de fermeture", 1, 1, 2, fermeture, nil, ErrDropClosed},
		// Stock de 1, déjà pris par l'acheteur 3 : l'acheteur 2 arrive trop tard.
		{"épuisé", 1, 1, 2, pendantLaVente, []int64{3}, ErrSoldOut},
		// À vous : l'acheteur 2 a déjà réservé (règle 2), il retente → ErrAlreadyOrdered.
		// Stock de 5 pour que ce ne soit pas « épuisé ».
		{"déjà commandé", 5, 1, 2, pendantLaVente, []int64{2}, ErrAlreadyOrdered},
	}

	for _, c := range cas {
		// t.Run crée un sous-test par cas : en cas d'échec, on voit lequel.
		t.Run(c.nom, func(t *testing.T) {
			db := newTestDB(t)
			seedDrop(t, db, c.stock)
			repo := NewSQLiteOrderRepository(db)

			// Mise en place : ces acheteurs réservent avant la tentative testée.
			for _, acheteur := range c.dejaReserve {
				if _, err := repo.Reserve(context.Background(), 1, acheteur, pendantLaVente); err != nil {
					t.Fatalf("préparation de la réservation de l'acheteur %d : %v", acheteur, err)
				}
			}

			_, err := repo.Reserve(context.Background(), c.dropID, c.acheteur, c.now)
			if !errors.Is(err, c.attendu) {
				t.Errorf("erreur attendue %v, obtenue %v", c.attendu, err)
			}
		})
	}
}

// TestCountActive vérifie qu'on ne compte que les commandes qui occupent une paire :
// reserved, payment_pending et paid. Une commande expirée a rendu sa paire.
func TestCountActive(t *testing.T) {
	db := newTestDB(t)
	seedDrop(t, db, 5)
	repo := NewSQLiteOrderRepository(db)
	ctx := context.Background()

	// Drop sans commande : zéro (et pas une erreur).
	if n, err := repo.CountActive(ctx, 1); err != nil || n != 0 {
		t.Fatalf("0 commande attendue, %d obtenue (erreur : %v)", n, err)
	}

	// Deux acheteurs réservent : deux commandes actives.
	for _, acheteur := range []int64{2, 3} {
		if _, err := repo.Reserve(ctx, 1, acheteur, pendantLaVente); err != nil {
			t.Fatalf("réservation de l'acheteur %d : %v", acheteur, err)
		}
	}
	// Une troisième commande, expirée : insérée directement, elle ne doit pas compter.
	_, err := db.Exec(`INSERT INTO orders (drop_id, buyer_id, status, reserved_at)
		VALUES (1, 4, 'expired', ?)`, pendantLaVente.Format(time.RFC3339))
	if err != nil {
		t.Fatalf("insertion de la commande expirée : %v", err)
	}

	n, err := repo.CountActive(ctx, 1)
	if err != nil {
		t.Fatalf("CountActive a renvoyé une erreur : %v", err)
	}
	if n != 2 {
		t.Errorf("2 commandes actives attendues, %d obtenue(s)", n)
	}
}

// TestGetByID vérifie la lecture d'une commande (statut, dates, paid_at NULL puis renseigné)
// et l'erreur ErrNotFound pour une commande inconnue.
func TestGetByID(t *testing.T) {
	db := newTestDB(t)
	seedDrop(t, db, 5)
	repo := NewSQLiteOrderRepository(db)
	ctx := context.Background()

	creee, err := repo.Reserve(ctx, 1, 2, pendantLaVente)
	if err != nil {
		t.Fatalf("réservation : %v", err)
	}

	// Commande tout juste réservée : paid_at vaut NULL, donc PaidAt doit valoir nil.
	order, err := repo.GetByID(ctx, creee.ID)
	if err != nil {
		t.Fatalf("GetByID a renvoyé une erreur : %v", err)
	}
	if order.ID != creee.ID || order.DropID != 1 || order.BuyerID != 2 {
		t.Errorf("commande inattendue : %+v", order)
	}
	if order.Status != model.StatusReserved {
		t.Errorf("statut %q attendu, %q obtenu", model.StatusReserved, order.Status)
	}
	if !order.ReservedAt.Equal(pendantLaVente) {
		t.Errorf("date de réservation %v attendue, %v obtenue", pendantLaVente, order.ReservedAt)
	}
	if order.PaidAt != nil {
		t.Errorf("PaidAt devrait valoir nil, obtenu %v", order.PaidAt)
	}

	// Une fois payée, PaidAt doit être renseigné avec la bonne date.
	paiement := pendantLaVente.Add(time.Minute)
	if _, err := db.Exec(`UPDATE orders SET status = 'paid', paid_at = ? WHERE id = ?`,
		paiement.Format(time.RFC3339), creee.ID); err != nil {
		t.Fatalf("simulation du paiement : %v", err)
	}
	order, err = repo.GetByID(ctx, creee.ID)
	if err != nil {
		t.Fatalf("GetByID (commande payée) : %v", err)
	}
	if order.PaidAt == nil || !order.PaidAt.Equal(paiement) {
		t.Errorf("PaidAt %v attendu, %v obtenu", paiement, order.PaidAt)
	}

	// Une commande inconnue donne ErrNotFound (le handler répond 404).
	if _, err := repo.GetByID(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ErrNotFound attendue, obtenu : %v", err)
	}
}

// TestUpdateStatus vérifie que le changement n'a lieu que si le statut de départ est le bon,
// et qu'une commande annulée rend sa paire.
func TestUpdateStatus(t *testing.T) {
	db := newTestDB(t)
	seedDrop(t, db, 5)
	repo := NewSQLiteOrderRepository(db)
	ctx := context.Background()

	order, err := repo.Reserve(ctx, 1, 2, pendantLaVente)
	if err != nil {
		t.Fatalf("réservation : %v", err)
	}

	// Mauvais statut de départ : rien ne change.
	modifiee, err := repo.UpdateStatus(ctx, order.ID, model.StatusPaid, model.StatusCancelled)
	if err != nil || modifiee {
		t.Fatalf("aucune modification attendue, obtenu %v (erreur : %v)", modifiee, err)
	}
	if lue, _ := repo.GetByID(ctx, order.ID); lue.Status != model.StatusReserved {
		t.Errorf("la commande devrait être restée reserved, obtenu %q", lue.Status)
	}

	// Bon statut de départ : la commande passe à cancelled.
	modifiee, err = repo.UpdateStatus(ctx, order.ID, model.StatusReserved, model.StatusCancelled)
	if err != nil || !modifiee {
		t.Fatalf("une modification était attendue, obtenu %v (erreur : %v)", modifiee, err)
	}
	if lue, _ := repo.GetByID(ctx, order.ID); lue.Status != model.StatusCancelled {
		t.Errorf("statut %q attendu, %q obtenu", model.StatusCancelled, lue.Status)
	}

	// Deuxième tentative : la commande n'est plus « reserved », donc plus de modification.
	if modifiee, _ := repo.UpdateStatus(ctx, order.ID, model.StatusReserved, model.StatusCancelled); modifiee {
		t.Error("une commande déjà annulée ne doit pas être modifiée une 2e fois")
	}

	// La paire est rendue : plus aucune commande active.
	if n, err := repo.CountActive(ctx, 1); err != nil || n != 0 {
		t.Errorf("0 commande active attendue, %d obtenue (erreur : %v)", n, err)
	}
}

// TestMarkPaid vérifie que le paiement n'est enregistré (statut et date) que depuis
// payment_pending, et jamais depuis un autre statut.
func TestMarkPaid(t *testing.T) {
	db := newTestDB(t)
	seedDrop(t, db, 5)
	repo := NewSQLiteOrderRepository(db)
	ctx := context.Background()
	paiement := pendantLaVente.Add(time.Minute)

	order, err := repo.Reserve(ctx, 1, 2, pendantLaVente)
	if err != nil {
		t.Fatalf("réservation : %v", err)
	}

	// Depuis « reserved » : refusé, la commande n'est pas passée par payment_pending.
	if modifiee, err := repo.MarkPaid(ctx, order.ID, paiement); err != nil || modifiee {
		t.Fatalf("aucun paiement attendu depuis reserved, obtenu %v (erreur : %v)", modifiee, err)
	}

	// Depuis payment_pending : la commande passe à paid, avec sa date.
	if _, err := repo.UpdateStatus(ctx, order.ID, model.StatusReserved, model.StatusPaymentPending); err != nil {
		t.Fatalf("passage en paiement : %v", err)
	}
	if modifiee, err := repo.MarkPaid(ctx, order.ID, paiement); err != nil || !modifiee {
		t.Fatalf("un paiement était attendu, obtenu %v (erreur : %v)", modifiee, err)
	}
	lue, err := repo.GetByID(ctx, order.ID)
	if err != nil {
		t.Fatalf("lecture : %v", err)
	}
	if lue.Status != model.StatusPaid {
		t.Errorf("statut %q attendu, %q obtenu", model.StatusPaid, lue.Status)
	}
	if lue.PaidAt == nil || !lue.PaidAt.Equal(paiement) {
		t.Errorf("PaidAt %v attendu, %v obtenu", paiement, lue.PaidAt)
	}

	// Une 2e tentative ne change plus rien (déjà payée).
	if modifiee, _ := repo.MarkPaid(ctx, order.ID, paiement); modifiee {
		t.Error("une commande déjà payée ne doit pas être payée une 2e fois")
	}
}

// ajouterCommande insère directement une commande avec le statut voulu (sans passer par Reserve),
// pour préparer des cas précis.
func ajouterCommande(t *testing.T, db *sql.DB, acheteurID int64, statut string) {
	t.Helper()

	_, err := db.Exec(
		`INSERT INTO orders (drop_id, buyer_id, status, reserved_at) VALUES (1, ?, ?, ?)`,
		acheteurID, statut, pendantLaVente.Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("préparation d'une commande %q : %v", statut, err)
	}
}

// TestStatsByDrop vérifie les comptes par statut, les paires restantes et le chiffre d'affaires.
func TestStatsByDrop(t *testing.T) {
	db := newTestDB(t)
	seedDrop(t, db, 10) // vendeur 1, acheteurs 2 à 4, stock 10, prix 10000 centimes
	if _, err := db.Exec(`INSERT INTO users (email, password_hash, role) VALUES ('acheteur4@test.fr', 'hash', 'buyer')`); err != nil {
		t.Fatalf("préparation de l'acheteur 5 : %v", err)
	}
	repo := NewSQLiteOrderRepository(db)
	ctx := context.Background()

	// Un drop sans aucune commande : tout est à zéro, toutes les paires restent disponibles.
	vide, err := repo.StatsByDrop(ctx, 1)
	if err != nil {
		t.Fatalf("StatsByDrop (drop sans commande) : %v", err)
	}
	if vide.SellerID != 1 || vide.Stock != 10 || vide.Remaining != 10 || vide.Revenue != 0 ||
		vide.Reserved != 0 || vide.PaymentPending != 0 || vide.Paid != 0 {
		t.Errorf("statistiques d'un drop vide inattendues : %+v", vide)
	}

	// 1 réservée, 1 en paiement, 2 payées : 4 paires occupées.
	ajouterCommande(t, db, 2, "reserved")
	ajouterCommande(t, db, 3, "payment_pending")
	ajouterCommande(t, db, 4, "paid")
	ajouterCommande(t, db, 5, "paid")
	// Ces commandes ont rendu leur paire : elles ne comptent pas (l'acheteur 2 en a même
	// plusieurs, ce que l'index unique autorise puisqu'elles ne sont plus actives).
	ajouterCommande(t, db, 2, "cancelled")
	ajouterCommande(t, db, 2, "expired")
	ajouterCommande(t, db, 3, "payment_failed")

	stats, err := repo.StatsByDrop(ctx, 1)
	if err != nil {
		t.Fatalf("StatsByDrop : %v", err)
	}
	attendu := model.DropStats{
		SellerID: 1, Stock: 10, Reserved: 1, PaymentPending: 1, Paid: 2,
		Remaining: 6,     // 10 - 1 - 1 - 2
		Revenue:   20000, // 2 paires payées x 10000 centimes
	}
	if stats != attendu {
		t.Errorf("statistiques attendues %+v, obtenues %+v", attendu, stats)
	}

	// Cohérence avec CountActive : mêmes statuts, donc 4 commandes actives.
	if actives, err := repo.CountActive(ctx, 1); err != nil || actives != 4 {
		t.Errorf("CountActive : 4 attendu, %d obtenu (erreur : %v)", actives, err)
	}

	// Un drop inexistant donne ErrDropNotFound (le handler répond 404).
	if _, err := repo.StatsByDrop(ctx, 999); !errors.Is(err, ErrDropNotFound) {
		t.Errorf("ErrDropNotFound attendue, obtenu : %v", err)
	}
}

// TestStatsByDrop_SurventeVisible vérifie que « restantes » n'est jamais ramené à zéro :
// si deux commandes payées existaient pour une seule paire, le nombre serait négatif, et c'est
// ce que le simulateur cmd/rush surveillera pour détecter une survente.
func TestStatsByDrop_SurventeVisible(t *testing.T) {
	db := newTestDB(t)
	seedDrop(t, db, 1) // une seule paire
	repo := NewSQLiteOrderRepository(db)

	ajouterCommande(t, db, 2, "paid")
	ajouterCommande(t, db, 3, "paid") // survente simulée directement en base

	stats, err := repo.StatsByDrop(context.Background(), 1)
	if err != nil {
		t.Fatalf("StatsByDrop : %v", err)
	}
	if stats.Remaining != -1 {
		t.Errorf("-1 paire restante attendue (survente d'une paire), %d obtenue", stats.Remaining)
	}
}
