// drop_test.go (repository) : tests de l'accès aux drops en base (List, GetByID).

package repository

import (
	"context"
	"database/sql"
	"errors" // ajouté : pour errors.Is dans TestDropGetByID_Inconnu
	"path/filepath"
	"testing"
	"time" // ajouté : dates des drops créés dans les tests de Create

	"dropzone/internal/database"
	"dropzone/internal/model"
)

// newTestDB ouvre une base SQLite temporaire, avec le vrai schéma.
// t.Helper() fait pointer les erreurs vers le test appelant, pas vers cette fonction.
// t.Cleanup() ferme la base à la fin du test, quoi qu'il arrive.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()

	// t.TempDir() : dossier temporaire supprimé automatiquement après le test
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("ouverture de la base de test : %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// TestList_BaseVide vérifie que List renvoie une liste vide (et non nil) sans drop.
func TestList_BaseVide(t *testing.T) {
	repo := NewSQLiteDropRepository(newTestDB(t))

	drops, err := repo.List(context.Background())
	if err != nil {
		t.Fatalf("List a renvoyé une erreur : %v", err)
	}
	// nil donnerait "null" en JSON au lieu de "[]"
	if drops == nil {
		t.Error("List a renvoyé nil, une liste vide était attendue")
	}
	if len(drops) != 0 {
		t.Errorf("0 drop attendu, %d obtenu(s)", len(drops))
	}
}

// TestList_AvecDrops vérifie la lecture, la conversion des dates et le tri (récent d'abord).
func TestList_AvecDrops(t *testing.T) {
	db := newTestDB(t)
	repo := NewSQLiteDropRepository(db)

	// Données de départ : un vendeur (clé étrangère) et deux drops
	requetes := []string{
		`INSERT INTO users (email, password_hash, role) VALUES ('vendeur@test.fr', 'hash', 'seller')`,
		`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
VALUES ('Ancien', 10000, 50, '2026-01-01T10:00:00Z', '2026-01-02T10:00:00Z', 1)`,
		`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
VALUES ('Récent', 12999, 100, '2026-06-01T10:00:00Z', '2026-06-02T10:00:00Z', 1)`,
	}
	for _, q := range requetes {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("préparation des données : %v", err)
		}
	}

	drops, err := repo.List(context.Background())
	if err != nil {
		t.Fatalf("List a renvoyé une erreur : %v", err)
	}
	if len(drops) != 2 {
		t.Fatalf("2 drops attendus, %d obtenu(s)", len(drops))
	}

	// Tri : le plus récent en premier
	if drops[0].Product != "Récent" {
		t.Errorf("premier drop : %q attendu, %q obtenu", "Récent", drops[0].Product)
	}
	if drops[0].Price != 12999 || drops[0].Stock != 100 {
		t.Errorf("prix/stock incorrects : %d / %d", drops[0].Price, drops[0].Stock)
	}
	// Dates : le texte de la base doit avoir été converti en time.Time
	if drops[0].OpensAt.Year() != 2026 || drops[0].OpensAt.Month() != 6 {
		t.Errorf("date d'ouverture mal convertie : %v", drops[0].OpensAt)
	}
	if !drops[0].ClosesAt.After(drops[0].OpensAt) {
		t.Errorf("la fermeture doit être après l'ouverture : %v / %v", drops[0].OpensAt, drops[0].ClosesAt)
	}
}

// TestDropGetByID_Existant vérifie qu'un drop présent en base est relu avec les bons champs.
func TestDropGetByID_Existant(t *testing.T) {
	db := newTestDB(t)
	repo := NewSQLiteDropRepository(db)

	// Données de départ, comme dans TestList_AvecDrops : un vendeur puis un drop.
	requetes := []string{
		`INSERT INTO users (email, password_hash, role) VALUES ('vendeur@test.fr', 'hash', 'seller')`,
		`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
VALUES ('Sneaker', 15000, 20, '2026-06-01T10:00:00Z', '2026-06-02T10:00:00Z', 1)`,
	}
	for _, q := range requetes {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("préparation des données : %v", err)
		}
	}

	// Base neuve : le premier drop inséré a l'id 1.
	d, err := repo.GetByID(context.Background(), 1)
	if err != nil {
		t.Fatalf("GetByID a renvoyé une erreur : %v", err)
	}
	// Les champs lus doivent correspondre à ceux insérés.
	if d.Product != "Sneaker" || d.Price != 15000 || d.Stock != 20 || d.SellerID != 1 {
		t.Errorf("drop incorrect : %+v", d)
	}
	// Les dates texte doivent avoir été converties en time.Time.
	if !d.ClosesAt.After(d.OpensAt) {
		t.Errorf("dates mal converties : %v / %v", d.OpensAt, d.ClosesAt)
	}
}

// TestDropGetByID_Inconnu vérifie qu'un id absent renvoie ErrNotFound (→ 404 dans le handler).
func TestDropGetByID_Inconnu(t *testing.T) {
	repo := NewSQLiteDropRepository(newTestDB(t))

	_, err := repo.GetByID(context.Background(), 9999) // aucun drop dans une base vide
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
}

// TestDropCreate_RelectureParGetByID vérifie qu'un drop créé reçoit un id
// et qu'on le relit à l'identique.
func TestDropCreate_RelectureParGetByID(t *testing.T) {
	db := newTestDB(t)
	repo := NewSQLiteDropRepository(db)

	// Le vendeur doit exister : seller_id est une clé étrangère.
	if _, err := db.Exec(`INSERT INTO users (email, password_hash, role) VALUES ('vendeur@test.fr', 'hash', 'seller')`); err != nil {
		t.Fatalf("préparation du vendeur : %v", err)
	}

	ouverture := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	cree, err := repo.Create(context.Background(), model.Drop{
		Product:     "Sneaker",
		Description: "Édition limitée",
		Price:       15000,
		Stock:       20,
		OpensAt:     ouverture,
		ClosesAt:    ouverture.Add(24 * time.Hour),
		SellerID:    1,
	})
	if err != nil {
		t.Fatalf("Create a renvoyé une erreur : %v", err)
	}
	if cree.ID <= 0 {
		t.Fatalf("un id positif était attendu, obtenu %d", cree.ID)
	}

	// Relecture depuis la base : les champs doivent être ceux enregistrés.
	lu, err := repo.GetByID(context.Background(), cree.ID)
	if err != nil {
		t.Fatalf("GetByID après Create : %v", err)
	}
	if lu.Product != "Sneaker" || lu.Description != "Édition limitée" || lu.Price != 15000 || lu.Stock != 20 || lu.SellerID != 1 {
		t.Errorf("drop relu incorrect : %+v", lu)
	}
	// Equal compare l'instant, quel que soit le fuseau.
	if !lu.OpensAt.Equal(ouverture) || !lu.ClosesAt.Equal(ouverture.Add(24*time.Hour)) {
		t.Errorf("dates relues incorrectes : %v / %v", lu.OpensAt, lu.ClosesAt)
	}
}

// TestDropCreate_VendeurInconnu vérifie que la clé étrangère refuse un seller_id inexistant.
func TestDropCreate_VendeurInconnu(t *testing.T) {
	repo := NewSQLiteDropRepository(newTestDB(t))

	ouverture := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	_, err := repo.Create(context.Background(), model.Drop{
		Product: "Sneaker", Price: 15000, Stock: 20,
		OpensAt: ouverture, ClosesAt: ouverture.Add(time.Hour),
		SellerID: 999, // aucun utilisateur n'a cet id
	})
	if err == nil {
		t.Fatal("une erreur était attendue pour un vendeur inexistant")
	}
}
