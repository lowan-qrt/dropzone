// auth.go (handler) : routes HTTP d'inscription et de connexion, qui traduisent les requêtes en appels au service.

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"dropzone/internal/model"
	"dropzone/internal/repository"
	"dropzone/internal/service"
)

// AuthService : ce dont le handler a besoin (le contrat), rien de plus.
// Déclarée ici (côté consommateur) pour pouvoir y brancher un faux service dans les tests.
type AuthService interface {
	// Register crée un compte et renvoie l'utilisateur créé.
	Register(ctx context.Context, email, password string, role model.Role) (model.User, error)
	// Login vérifie les identifiants et renvoie un jeton JWT.
	Login(ctx context.Context, email, password string) (string, error)
}

// AuthHandler traduit les requêtes HTTP d'authentification en appels au service.
type AuthHandler struct {
	service AuthService // l'INTERFACE, pas le service concret
}

// NewAuthHandler crée un handler branché sur le service donné.
//
// # Paramètres
//
//   - s : le service d'authentification (le vrai en production, un faux dans les tests)
func NewAuthHandler(s AuthService) *AuthHandler {
	return &AuthHandler{service: s}
}

// authRequest : corps JSON attendu par /auth/register et /auth/login.
// Le rôle ne sert qu'à l'inscription : il est ignoré au login.
type authRequest struct {
	Email    string     `json:"email"`
	Password string     `json:"password"`
	Role     model.Role `json:"role"`
}

// tokenResponse : corps JSON renvoyé par /auth/login, {"token": "..."}.
type tokenResponse struct {
	Token string `json:"token"`
}

// Register répond à POST /auth/register.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (corps JSON : email, password, role)
//
// # Réponses
//
//   - 201 : l'utilisateur créé (sans le hash, grâce à json:"-")
//   - 400 : JSON illisible
//   - 422 : données invalides
//   - 409 : e-mail déjà utilisé
//   - 500 : le service a échoué
func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	// 1. Lecture du corps : si le JSON est illisible, on s'arrête là (400).
	var req authRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "corps JSON illisible")
		return
	}

	// 2. Appel du service. r.Context() transmet l'annulation jusqu'à la base.
	u, err := h.service.Register(r.Context(), req.Email, req.Password, req.Role)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	// 3. Succès : 201 Created avec l'utilisateur.
	writeJSON(w, http.StatusCreated, u)
}

// Login répond à POST /auth/login.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (corps JSON : email, password)
//
// # Réponses
//
//   - 200 : {"token": "..."}
//   - 400 : JSON illisible
//   - 401 : identifiants incorrects (même réponse pour un e-mail inconnu)
//   - 500 : le service a échoué
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	// 1. Lecture du corps.
	var req authRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "corps JSON illisible")
		return
	}

	// 2. Appel du service.
	token, err := h.service.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	// 3. Succès : 200 avec le jeton.
	writeJSON(w, http.StatusOK, tokenResponse{Token: token})
}

// writeAuthError traduit une erreur du service en réponse HTTP.
// errors.Is retrouve l'erreur même si le service l'a enveloppée avec %w.
func writeAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidInput):
		writeError(w, http.StatusUnprocessableEntity, "e-mail, mot de passe ou rôle invalide")
	case errors.Is(err, repository.ErrEmailTaken):
		writeError(w, http.StatusConflict, "cet e-mail est déjà utilisé")
	case errors.Is(err, service.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "identifiants incorrects")
	default:
		// Message générique : le détail technique reste côté serveur.
		writeError(w, http.StatusInternalServerError, "erreur interne du serveur")
	}
}
