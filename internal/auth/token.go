// Fabrication et vérification des jetons JWT.
package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"dropzone/internal/model"
)

// Durée de vie d'un jeton.
const TokenTTL = 24 * time.Hour

// Message "jeton refusé" pour que le middleware puisse répondre 401.
var ErrInvalidToken = errors.New("jeton invalide")

// Détermine les droits d'accès temporaires : qui, quel rôle, jusqu'à quand.
// Jamais de mot de passe : le contenu est lisible par tous.
type claims struct {
	UserID               int64      `json:"uid"`  // même type que User.ID
	Role                 model.Role `json:"role"` // "buyer" ou "seller"
	jwt.RegisteredClaims            // champs standards, dont l'expiration (exp)
}

// NewToken fabrique un jeton signé en HS256 pour un utilisateur.
// ttl en paramètre : permet de tester un jeton expiré sans attendre 24 h.
func NewToken(secret string, userID int64, role model.Role, ttl time.Duration) (string, error) {
	c := claims{
		UserID: userID,
		Role:   role,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(ttl)), // exp
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)

	// On signe le jeton avec le secret : impossible de fabriquer un faux sans lui.
	signed, err := tok.SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("signature du jeton : %w", err)
	}
	return signed, nil
}

// ParseToken vérifie le jeton et s'assure de sa validité.
func ParseToken(secret, token string) (userID int64, role model.Role, err error) {
	c := &claims{}

	// WithValidMethods : on impose l'utilisation de HS256 (HMAC).
	// Evite qu'un attaquant puisse proposer un jeton non autorisé.
	_, err = jwt.ParseWithClaims(token, c,
		func(t *jwt.Token) (any, error) { return []byte(secret), nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(), // Refuse un jeton qui n'a pas de date d'expiration
	)
	if err != nil {
		// On conserve le contexte de l'erreur en y ajoutant le détail.
		return 0, "", fmt.Errorf("%w : %v", ErrInvalidToken, err)
	}
	return c.UserID, c.Role, nil
}
