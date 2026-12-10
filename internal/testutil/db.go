// db.go (testutil) : base SQLite temporaire pour les tests de plusieurs packages.

package testutil

import (
	"database/sql"
	"path/filepath"
	"testing"

	"dropzone/internal/database"
)

// NewDB ouvre une base SQLite temporaire, avec le vrai schéma.
//
// Pourquoi ce package : un fichier _test.go n'est visible que de son propre package.
// Le helper newTestDB du package repository ne peut donc pas servir au package service
// (test de concurrence). Ce fichier, qui n'est pas un _test.go, s'importe de partout.
//
// # Paramètres
//
//   - t : le test en cours (t.TempDir donne un dossier supprimé automatiquement à la fin)
//
// # Retour
//
// La connexion, fermée automatiquement à la fin du test (t.Cleanup).
func NewDB(t *testing.T) *sql.DB {
	t.Helper() // les erreurs pointent vers le test appelant, pas vers cette fonction

	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("ouverture de la base de test : %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
