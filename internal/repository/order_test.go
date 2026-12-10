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
