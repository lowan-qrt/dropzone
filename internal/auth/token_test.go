// token_test.go : tests de la création et de la vérification des jetons JWT.
package auth

import (
	"errors"
	"testing"
	"time"

	"dropzone/internal/model"
)

const secretTest = "secret-de-test"

// mustNewToken crée un jeton ou arrête le test si la création échoue (évite les faux positifs).
// t.Helper() : en cas d'échec, Go affiche la ligne du test appelant, plus utile pour déboguer.
func mustNewToken(t *testing.T, secret string, role model.Role, ttl time.Duration) string {
	t.Helper()
	token, err := NewToken(secret, 42, role, ttl)
	if err != nil {
		t.Fatalf("erreur inattendue à la création : %v", err)
	}
	return token
}

// Aller-retour : un jeton créé doit être relu à l'identique.
func TestToken_AllerRetour(t *testing.T) {
	token := mustNewToken(t, secretTest, model.RoleSeller, TokenTTL)
	userID, role, err := ParseToken(secretTest, token)
	if err != nil {
		t.Fatalf("le jeton devrait être valide : %v", err)
	}
	if userID != 42 || role != model.RoleSeller {
		t.Errorf("contenu inattendu : id=%d, rôle=%s", userID, role)
	}
}

// Signé avec un autre secret = jeton falsifié, il doit être refusé.
func TestToken_MauvaisSecret(t *testing.T) {
	token := mustNewToken(t, "autre-secret", model.RoleBuyer, TokenTTL)
	if _, _, err := ParseToken(secretTest, token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("attendu ErrInvalidToken, obtenu : %v", err)
	}
}

// Durée négative = jeton périmé dès sa création, il doit être refusé.
func TestToken_Expire(t *testing.T) {
	token := mustNewToken(t, secretTest, model.RoleBuyer, -time.Minute)
	if _, _, err := ParseToken(secretTest, token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("attendu ErrInvalidToken, obtenu : %v", err)
	}
}

// Une chaîne qui n'est pas un JWT valide doit être refusée.
func TestToken_TexteAuHasard(t *testing.T) {
	if _, _, err := ParseToken(secretTest, "pas-un-jeton"); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("attendu ErrInvalidToken, obtenu : %v", err)
	}
}
