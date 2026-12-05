// user.go : structure User et rôles (acheteur / vendeur).

package model

// Role définit les droits d'un utilisateur.
type Role string

const (
	RoleBuyer  Role = "buyer"  // acheteur : peut passer des commandes
	RoleSeller Role = "seller" // vendeur : peut créer et gérer des drops
)

// User représente un utilisateur de l'API, acheteur ou vendeur.
type User struct {
	ID           int64  `json:"id"`    // identifiant unique, attribué par la base
	Email        string `json:"email"` // e-mail de connexion
	PasswordHash string `json:"-"`     // mot de passe haché (bcrypt), jamais renvoyé dans le JSON
	Role         Role   `json:"role"`  // droits : acheteur ou vendeur
}
