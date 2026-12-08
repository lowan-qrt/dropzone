package repository

import (
	"context"
	"errors"
	"testing"

	"dropzone/internal/model"
)

// userTest renvoie un utilisateur valide (rôle accepté par le CHECK de la table).
func userTest() model.User {
	return model.User{Email: "smauroy@test.fr", PasswordHash: "hash", Role: model.RoleBuyer}
}

// TestUserCreate_AttribueID vérifie que Create renvoie l'utilisateur avec l'ID donné par la base.
func TestUserCreate_AttribueID(t *testing.T) {
	repo := NewSQLiteUserRepository(newTestDB(t))

	u, err := repo.Create(context.Background(), userTest())
	if err != nil {
		t.Fatalf("Create a renvoyé une erreur : %v", err)
	}
	if u.ID == 0 {
		t.Error("l'ID devrait être attribué par la base")
	}
}

// TestUserGetByEmail_Relire vérifie qu'un utilisateur créé est relu à l'identique.
func TestUserGetByEmail_Relire(t *testing.T) {
	repo := NewSQLiteUserRepository(newTestDB(t))
	ctx := context.Background()

	created, err := repo.Create(ctx, userTest())
	if err != nil {
		t.Fatalf("préparation des données : %v", err)
	}
	got, err := repo.GetByEmail(ctx, "smauroy@test.fr")
	if err != nil {
		t.Fatalf("GetByEmail a renvoyé une erreur : %v", err)
	}
	// On compare champ par champ, y compris le hash (nécessaire au login en A4).
	if got.ID != created.ID || got.Email != created.Email ||
		got.PasswordHash != created.PasswordHash || got.Role != created.Role {
		t.Errorf("utilisateur relu différent : %+v", got)
	}
}

// TestUserCreate_Doublon vérifie qu'un e-mail déjà pris renvoie ErrEmailTaken.
func TestUserCreate_Doublon(t *testing.T) {
	repo := NewSQLiteUserRepository(newTestDB(t))
	ctx := context.Background()

	if _, err := repo.Create(ctx, userTest()); err != nil {
		t.Fatalf("préparation des données : %v", err)
	}
	if _, err := repo.Create(ctx, userTest()); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("ErrEmailTaken attendue, obtenu : %v", err)
	}
}

// TestUserGetByEmail_Inconnu vérifie qu'un e-mail absent renvoie ErrNotFound.
func TestUserGetByEmail_Inconnu(t *testing.T) {
	repo := NewSQLiteUserRepository(newTestDB(t))

	if _, err := repo.GetByEmail(context.Background(), "personne@test.fr"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ErrNotFound attendue, obtenu : %v", err)
	}
}
