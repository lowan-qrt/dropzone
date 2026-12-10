package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dropzone/internal/model"
	"dropzone/internal/repository"
	"dropzone/internal/service"
)

// fakeAuthService est un faux service : il renvoie ce qu'on lui a configuré,
// sans passer par le repository ni la base.
type fakeAuthService struct {
	user  model.User // ce que Register doit renvoyer
	token string     // ce que Login doit renvoyer
	err   error      // l'erreur à renvoyer (nil = aucune)
}

// Vérification à la compilation : le faux respecte l'interface du handler.
var _ AuthService = (*fakeAuthService)(nil)

// Register satisfait l'interface AuthService du handler.
func (f *fakeAuthService) Register(_ context.Context, _, _ string, _ model.Role) (model.User, error) {
	return f.user, f.err
}

// Login satisfait l'interface AuthService du handler.
func (f *fakeAuthService) Login(_ context.Context, _, _ string) (string, error) {
	return f.token, f.err
}

// Corps JSON valide, réutilisé par plusieurs cas.
const authBodyOK = `{"email":"smauroy@test.fr","password":"motdepasse","role":"buyer"}`

// Message d'une panne simulée : il ne doit jamais apparaître dans la réponse.
const panneInterne = "table users introuvable"

// checkAPIError vérifie qu'une réponse d'erreur suit le format APIError
// et ne contient pas le message interne.
func checkAPIError(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	var apiErr APIError
	if err := json.NewDecoder(rec.Body).Decode(&apiErr); err != nil {
		t.Fatalf("JSON d'erreur invalide : %v", err)
	}
	// Error doit être le libellé standard du code (ex. "Conflict" pour 409).
	if apiErr.Error != http.StatusText(status) {
		t.Errorf("libellé %q attendu, %q obtenu", http.StatusText(status), apiErr.Error)
	}
	if apiErr.Message == panneInterne {
		t.Error("le message interne ne doit pas être renvoyé au client")
	}
}

// TestAuthHandler_Register vérifie un cas par code HTTP possible (test en table).
func TestAuthHandler_Register(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		svcErr     error
		wantStatus int
	}{
		{"succès", authBodyOK, nil, http.StatusCreated},
		{"JSON illisible", `{pas du json`, nil, http.StatusBadRequest},
		{"données invalides", authBodyOK, service.ErrInvalidInput, http.StatusUnprocessableEntity},
		{"e-mail déjà pris", authBodyOK, repository.ErrEmailTaken, http.StatusConflict},
		{"panne du service", authBodyOK, errors.New(panneInterne), http.StatusInternalServerError},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Préparer : le faux renvoie un utilisateur avec un hash reconnaissable.
			fake := &fakeAuthService{
				user: model.User{ID: 1, Email: "smauroy@test.fr", PasswordHash: "valeur-du-hash", Role: model.RoleBuyer},
				err:  tc.svcErr,
			}
			h := NewAuthHandler(fake)
			req := httptest.NewRequest(http.MethodPost, "/auth/register", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()

			// Agir : appel direct du handler, sans serveur.
			h.Register(rec, req)

			// Vérifier.
			if rec.Code != tc.wantStatus {
				t.Fatalf("code %d attendu, %d obtenu", tc.wantStatus, rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type %q attendu, %q obtenu", "application/json", ct)
			}
			if tc.wantStatus != http.StatusCreated {
				checkAPIError(t, rec, tc.wantStatus)
				return
			}
			// Succès : le hash ne doit pas sortir (json:"-" dans model.User).
			if strings.Contains(rec.Body.String(), "valeur-du-hash") {
				t.Error("le hash apparaît dans la réponse JSON")
			}
		})
	}
}

// TestAuthHandler_Login vérifie un cas par code HTTP possible (test en table).
func TestAuthHandler_Login(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		svcErr     error
		wantStatus int
	}{
		{"succès", authBodyOK, nil, http.StatusOK},
		{"JSON illisible", `{pas du json`, nil, http.StatusBadRequest},
		{"identifiants incorrects", authBodyOK, service.ErrInvalidCredentials, http.StatusUnauthorized},
		{"panne du service", authBodyOK, errors.New(panneInterne), http.StatusInternalServerError},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := NewAuthHandler(&fakeAuthService{token: "jeton-factice", err: tc.svcErr})
			req := httptest.NewRequest(http.MethodPost, "/auth/login", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()

			h.Login(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("code %d attendu, %d obtenu", tc.wantStatus, rec.Code)
			}
			if tc.wantStatus != http.StatusOK {
				checkAPIError(t, rec, tc.wantStatus)
				return
			}
			// Succès : on décode {"token": "..."} et on vérifie la valeur.
			var resp tokenResponse
			if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
				t.Fatalf("JSON invalide : %v", err)
			}
			if resp.Token != "jeton-factice" {
				t.Errorf("jeton %q attendu, %q obtenu", "jeton-factice", resp.Token)
			}
		})
	}
}
