// auth.go (service) : inscription et connexion des utilisateurs (règles métier).

package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dropzone/internal/auth"
	"dropzone/internal/model"
	"dropzone/internal/repository"
)

// ErrInvalidInput : données d'inscription invalides (le handler répondra 422).
var ErrInvalidInput = errors.New("données invalides")

// ErrInvalidCredentials : e-mail ou mot de passe incorrect (le handler répondra 401).
// Même erreur pour les deux cas : on ne révèle pas quels e-mails existent.
var ErrInvalidCredentials = errors.New("identifiants incorrects")

// AuthService regroupe les règles d'inscription et de connexion.
type AuthService struct {
	users  repository.UserRepository // l'interface, pas SQLite : remplaçable en test
	secret string                    // JWT_SECRET, pour signer les jetons
}

// NewAuthService crée le service à partir du repository et du secret JWT.
func NewAuthService(users repository.UserRepository, secret string) *AuthService {
	return &AuthService{users: users, secret: secret}
}

// Register valide les données, hache le mot de passe et enregistre l'utilisateur.
func (s *AuthService) Register(ctx context.Context, email, password string, role model.Role) (model.User, error) {
	// 1. Validation : chaque règle du guide renvoie ErrInvalidInput.
	if !strings.Contains(email, "@") {
		return model.User{}, fmt.Errorf("%w : e-mail sans @", ErrInvalidInput)
	}
	if len(password) < 8 {
		return model.User{}, fmt.Errorf("%w : mot de passe de moins de 8 caractères", ErrInvalidInput)
	}
	if role != model.RoleBuyer && role != model.RoleSeller {
		return model.User{}, fmt.Errorf("%w : rôle inconnu", ErrInvalidInput)
	}

	// 2. Hachage : seule l'empreinte sera stockée.
	hash, err := auth.HashPassword(password)
	if err != nil {
		return model.User{}, fmt.Errorf("inscription : %w", err)
	}

	// 3. Enregistrement. ErrEmailTaken passe grâce à %w : errors.Is la retrouvera (409).
	u, err := s.users.Create(ctx, model.User{Email: email, PasswordHash: hash, Role: role})
	if err != nil {
		return model.User{}, fmt.Errorf("inscription : %w", err)
	}
	return u, nil
}

// Login vérifie les identifiants et renvoie un jeton JWT signé.
func (s *AuthService) Login(ctx context.Context, email, password string) (token string, err error) {
	// 1. Recherche : e-mail inconnu = même réponse qu'un mauvais mot de passe.
	u, err := s.users.GetByEmail(ctx, email)
	if errors.Is(err, repository.ErrNotFound) {
		return "", ErrInvalidCredentials
	}
	if err != nil {
		return "", fmt.Errorf("connexion : %w", err) // vraie panne : 500
	}

	// 2. Vérification du mot de passe (version error).
	// Mauvais mot de passe → 401 ; autre souci (empreinte abîmée par exemple) → 500.
	if err := auth.CheckPassword(u.PasswordHash, password); err != nil {
		if errors.Is(err, auth.ErrInvalidPassword) {
			return "", ErrInvalidCredentials
		}
		return "", fmt.Errorf("connexion : %w", err)
	}

	// 3. Création du badge : id + rôle, valable 24 h.
	token, err = auth.NewToken(s.secret, u.ID, u.Role, auth.TokenTTL)
	if err != nil {
		return "", fmt.Errorf("connexion : %w", err)
	}
	return token, nil
}
