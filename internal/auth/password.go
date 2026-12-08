// Boîte à outils pour protéger les mots de passe.
package auth

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt" // le "mixeur" qui fabrique les empreintes
)

// Message prêt à l'emploi : permettra de répondre "accès refusé" (401) au lieu de "erreur serveur" (500).
var ErrInvalidPassword = errors.New("mot de passe incorrect")

// HashPassword transforme un mot de passe en empreinte à ranger en base.
// La fonction rend l'empreinte et une éventuelle erreur.
func HashPassword(password string) (string, error) {
	// []byte : bcrypt lit des octets, pas du texte → on convertit et on mixe le mot de passe
	// DefaultCost = lent exprès, objectif : gêner les pirates qui testent des millions de mot de passe.
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hachage du mot de passe : %w", err)
	}
	// On reconvertit en texte
	return string(hash), nil
}

// CheckPassword vérifie à la connexion que le mot de passe tapé est le bon.
// Rend nil (= rien) si c'est OK.
func CheckPassword(hash, password string) error {
	// On re-mixe le mot de passe tapé et on compare avec l'empreinte rangée.
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))

	// Mauvais mot de passe : on renvoie notre propre message.
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return ErrInvalidPassword
	}
	// Autre souci technique (empreinte abîmée par exemple).
	if err != nil {
		return fmt.Errorf("vérification du mot de passe : %w", err)
	}
	return nil
}
