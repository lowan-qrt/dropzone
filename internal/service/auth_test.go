package service

import (
	"context"
	"errors"
	"testing"

	"dropzone/internal/auth"
	"dropzone/internal/model"
	"dropzone/internal/repository"
)

const testSecret = "secret-de-test"

// fakeUserRepo : faux repository en mémoire (une map), sans base de données.
type fakeUserRepo struct {
	users  map[string]model.User // clé = e-mail
	nextID int64
}

// Vérification à la compilation : le faux respecte le même contrat que le vrai.
var _ repository.UserRepository = (*fakeUserRepo)(nil)

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: map[string]model.User{}}
}

// Create imite la base : refuse un e-mail déjà présent, attribue un ID.
func (f *fakeUserRepo) Create(_ context.Context, u model.User) (model.User, error) {
	if _, ok := f.users[u.Email]; ok {
		return model.User{}, repository.ErrEmailTaken
	}
	f.nextID++
	u.ID = f.nextID
	f.users[u.Email] = u
	return u, nil
}

// GetByEmail imite la base : ErrNotFound si l'e-mail est absent.
func (f *fakeUserRepo) GetByEmail(_ context.Context, email string) (model.User, error) {
	u, ok := f.users[email]
	if !ok {
		return model.User{}, repository.ErrNotFound
	}
	return u, nil
}

// TestRegister vérifie chaque règle de validation et chaque erreur (test en table).
func TestRegister(t *testing.T) {
	tests := []struct {
		name     string
		email    string
		password string
		role     model.Role
		wantErr  error // nil = succès attendu
	}{
		{"inscription valide", "smauroy@test.fr", "motdepasse", model.RoleBuyer, nil},
		{"8 caractères pile acceptés", "smauroy@test.fr", "12345678", model.RoleSeller, nil},
		{"e-mail sans @", "smauroy.test.fr", "motdepasse", model.RoleBuyer, ErrInvalidInput},
		{"mot de passe trop court", "smauroy@test.fr", "1234567", model.RoleBuyer, ErrInvalidInput},
		{"rôle inconnu", "smauroy@test.fr", "motdepasse", model.Role("admin"), ErrInvalidInput},
		{"e-mail déjà pris", "deja@test.fr", "motdepasse", model.RoleBuyer, repository.ErrEmailTaken},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Chaque cas part d'un faux repo qui contient déjà deja@test.fr.
			repo := newFakeUserRepo()
			repo.users["deja@test.fr"] = model.User{ID: 99, Email: "deja@test.fr"}
			svc := NewAuthService(repo, testSecret)

			u, err := svc.Register(context.Background(), tc.email, tc.password, tc.role)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("erreur attendue %v, obtenu : %v", tc.wantErr, err)
			}
			// En cas de succès, le mot de passe ne doit jamais être stocké en clair.
			if tc.wantErr == nil && u.PasswordHash == tc.password {
				t.Error("le mot de passe a été stocké sans hachage")
			}
		})
	}
}

// TestLogin vérifie la connexion réussie et les deux cas refusés (test en table).
func TestLogin(t *testing.T) {
	tests := []struct {
		name     string
		email    string
		password string
		wantErr  error
	}{
		{"connexion valide", "smauroy@test.fr", "motdepasse", nil},
		{"e-mail inconnu", "personne@test.fr", "motdepasse", ErrInvalidCredentials},
		{"mauvais mot de passe", "smauroy@test.fr", "mauvais123", ErrInvalidCredentials},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Préparer : smauroy est inscrite via le vrai Register.
			svc := NewAuthService(newFakeUserRepo(), testSecret)
			smauroy, err := svc.Register(context.Background(), "smauroy@test.fr", "motdepasse", model.RoleSeller)
			if err != nil {
				t.Fatalf("préparation des données : %v", err)
			}

			// Agir puis vérifier.
			token, err := svc.Login(context.Background(), tc.email, tc.password)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("erreur attendue %v, obtenu : %v", tc.wantErr, err)
			}
			// En cas de succès, le jeton doit contenir l'id et le rôle de smauroy.
			if tc.wantErr == nil {
				id, role, err := auth.ParseToken(testSecret, token)
				if err != nil || id != smauroy.ID || role != model.RoleSeller {
					t.Errorf("jeton incorrect : id=%d, rôle=%s, err=%v", id, role, err)
				}
			}
		})
	}
}
