package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dropzone/internal/auth"
	"dropzone/internal/model"
)

const mwSecret = "secret-de-test"

// mustToken crée un jeton de test (t.Helper : l'erreur pointe vers le test appelant).
func mustToken(t *testing.T, secret string, id int64, role model.Role, ttl time.Duration) string {
	t.Helper()
	token, err := auth.NewToken(secret, id, role, ttl)
	if err != nil {
		t.Fatalf("création du jeton : %v", err)
	}
	return token
}

// nextHandler : faux handler suivant. Il note s'il a été appelé et l'identité qu'il a reçue.
type nextHandler struct {
	called bool
	userID int64
	role   model.Role
}

func (n *nextHandler) serve(w http.ResponseWriter, r *http.Request) {
	n.called = true
	n.userID, n.role, _ = UserFromContext(r.Context())
	w.WriteHeader(http.StatusOK)
}

// TestRequireAuth vérifie chaque cas de l'en-tête Authorization (test en table).
func TestRequireAuth(t *testing.T) {
	tests := []struct {
		name       string
		header     string // valeur de Authorization ("" = absent)
		wantStatus int
	}{
		{"jeton valide", "Bearer " + mustToken(t, mwSecret, 7, model.RoleSeller, time.Hour), http.StatusOK},
		{"en-tête absent", "", http.StatusUnauthorized},
		{"sans Bearer", mustToken(t, mwSecret, 7, model.RoleSeller, time.Hour), http.StatusUnauthorized},
		{"Bearer sans jeton", "Bearer ", http.StatusUnauthorized},
		{"texte au hasard", "Bearer abc.def.ghi", http.StatusUnauthorized},
		{"autre secret", "Bearer " + mustToken(t, "autre-secret", 7, model.RoleSeller, time.Hour), http.StatusUnauthorized},
		{"jeton expiré", "Bearer " + mustToken(t, mwSecret, 7, model.RoleSeller, -time.Hour), http.StatusUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			next := &nextHandler{}
			h := RequireAuth(mwSecret)(next.serve) // fabrique → middleware → handler protégé

			req := httptest.NewRequest(http.MethodGet, "/protegee", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			h(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("code %d attendu, %d obtenu", tc.wantStatus, rec.Code)
			}
			// Refus : le handler suivant ne doit jamais être appelé.
			if tc.wantStatus != http.StatusOK {
				if next.called {
					t.Error("le handler suivant a été appelé malgré le refus")
				}
				checkAPIError(t, rec, tc.wantStatus) // helper de auth_test.go
				return
			}
			// Succès : le handler suivant lit bien l'identité du jeton.
			if next.userID != 7 || next.role != model.RoleSeller {
				t.Errorf("identité reçue : id=%d, rôle=%s", next.userID, next.role)
			}
		})
	}
}

// TestRequireRole vérifie le bon rôle, le mauvais rôle et l'absence d'utilisateur.
func TestRequireRole(t *testing.T) {
	tests := []struct {
		name       string
		withUser   bool       // un utilisateur est-il dans le contexte ?
		role       model.Role // son rôle
		wantStatus int
	}{
		{"bon rôle", true, model.RoleSeller, http.StatusOK},
		{"mauvais rôle", true, model.RoleBuyer, http.StatusForbidden},
		{"aucun utilisateur", false, "", http.StatusUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			next := &nextHandler{}
			h := RequireRole(model.RoleSeller, next.serve)

			req := httptest.NewRequest(http.MethodPost, "/drops", nil)
			// ContextWithUser simule un utilisateur connecté, sans jeton (usage prévu par le contrat).
			if tc.withUser {
				req = req.WithContext(ContextWithUser(req.Context(), 3, tc.role))
			}
			rec := httptest.NewRecorder()
			h(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("code %d attendu, %d obtenu", tc.wantStatus, rec.Code)
			}
			if tc.wantStatus != http.StatusOK && next.called {
				t.Error("le handler suivant a été appelé malgré le refus")
			}
		})
	}
}
