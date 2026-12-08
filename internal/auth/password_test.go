package auth

import (
	"errors"
	"testing"
)

// Le bon mot de passe doit être accepté.
func TestCheckPassword_BonMotDePasse(t *testing.T) {
	// On simule une inscription avec "secret123".
	hash, err := HashPassword("secret123")
	if err != nil {
		t.Fatalf("erreur inattendue au hachage : %v", err)
	}
	// On simule une connexion avec le même mot de passe.
	if err := CheckPassword(hash, "secret123"); err != nil {
		t.Errorf("le bon mot de passe devrait être accepté : %v", err)
	}
}

// Un mauvais mot de passe doit retourner ErrInvalidPassword.
func TestCheckPassword_MauvaisMotDePasse(t *testing.T) {
	hash, _ := HashPassword("secret123")
	if err := CheckPassword(hash, "mauvais"); !errors.Is(err, ErrInvalidPassword) {
		t.Errorf("attendu ErrInvalidPassword, obtenu : %v", err)
	}
}

// Le même mot de passe doit donner deux empreintes différentes.
// bcrypt ajoute le sel aléatoire.
func TestHashPassword_EmpreintesDifferentes(t *testing.T) {
	h1, _ := HashPassword("secret123")
	h2, _ := HashPassword("secret123")
	// Si les empreintes sont identiques, le salage ne fonctionne pas.
	if h1 == h2 {
		t.Error("empreintes identiques : le salage ne fonctionne pas")
	}
}
