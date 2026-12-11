// drop.go (service) : règles métier des drops, entre le handler et le repository.

package service

import (
	"context"
	"fmt"     // ajouté : pour envelopper l'erreur de comptage des commandes
	"strings" // ajouté : pour refuser un nom de produit vide ou fait d'espaces
	"time"    // pour time.Now() dans GetByID

	"dropzone/internal/model"
	"dropzone/internal/repository"
)

// ActiveOrderCounter : ce dont le service des drops a besoin côté commandes, rien de plus.
// Déclarée ici (côté consommateur) : le repository SQLite des commandes la satisfait
// sans modification, et le faux des tests n'a qu'une méthode à écrire.
type ActiveOrderCounter interface {
	// CountActive renvoie le nombre de commandes qui occupent une paire du drop
	// (reserved, payment_pending, paid).
	CountActive(ctx context.Context, dropID int64) (int, error)
}

// DropService porte les règles métier liées aux drops.
type DropService struct {
	repo   repository.DropRepository // l'INTERFACE, pas l'implémentation SQLite
	orders ActiveOrderCounter        // ajouté : pour calculer le stock restant
}

// NewDropService crée un service branché sur le repository donné.
//
// # Paramètres
//
//   - repo   : l'accès aux drops (le vrai SQLite en production, un faux dans les tests)
//   - orders : le compteur de commandes actives (le repository des commandes, ou un faux)
func NewDropService(repo repository.DropRepository, orders ActiveOrderCounter) *DropService {
	return &DropService{repo: repo, orders: orders}
}

// List renvoie les drops, du plus récent au plus ancien.
//
// # Paramètres
//
//   - ctx : contexte de la requête, transmis au repository (annulation)
//
// # Retour
//
// Les drops, ou l'erreur du repository. Pour l'instant, simple transmission : les règles métier (statut, filtres) viendront ici.
func (s *DropService) List(ctx context.Context) ([]model.Drop, error) {
	return s.repo.List(ctx)
}

// GetByID renvoie le drop d'identifiant id et son statut, calculé à l'instant présent.
//
// # Paramètres
//
//   - ctx : contexte de la requête, transmis au repository (annulation)
//   - id  : identifiant du drop recherché
//
// # Retour
//
// Le drop et son statut, ou une erreur :
// ErrNotFound si le drop n'existe pas (le handler la traduit en 404),
// une autre erreur si la lecture ou le comptage échoue (le handler répond 500).
func (s *DropService) GetByID(ctx context.Context, id int64) (model.Drop, model.DropStatus, error) {
	d, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return model.Drop{}, "", err // transmise telle quelle : errors.Is(err, ErrNotFound) reste vrai
	}

	// Stock restant = stock de départ - commandes qui occupent une paire.
	// Il n'est jamais stocké : on le recalcule à chaque lecture, comme le statut.
	actives, err := s.orders.CountActive(ctx, d.ID)
	if err != nil {
		return model.Drop{}, "", fmt.Errorf("comptage des commandes du drop %d : %w", id, err)
	}
	remaining := d.Stock - actives

	return d, d.Status(time.Now(), remaining), nil
}

// DropValidationError signale une donnée de drop invalide : le handler la traduira en 422.
// Message est rédigé pour le client : il ne contient aucun détail interne.
type DropValidationError struct {
	Message string
}

// Error satisfait l'interface error.
func (e *DropValidationError) Error() string {
	return e.Message
}

// validateDrop applique les règles du guide : produit non vide, prix ≥ 0,
// stock > 0, fermeture strictement après l'ouverture.
// Elle renvoie la première règle non respectée, ou nil si tout est valide.
func validateDrop(d model.Drop) error {
	if strings.TrimSpace(d.Product) == "" {
		return &DropValidationError{Message: "le produit est obligatoire"}
	}
	if d.Price < 0 {
		return &DropValidationError{Message: "le prix ne peut pas être négatif"}
	}
	if d.Stock <= 0 {
		return &DropValidationError{Message: "le stock doit être supérieur à 0"}
	}
	// After est strict : une fermeture égale à l'ouverture est refusée.
	if !d.ClosesAt.After(d.OpensAt) {
		return &DropValidationError{Message: "la fermeture doit être après l'ouverture"}
	}
	return nil
}

// Create valide puis enregistre un nouveau drop pour le vendeur donné.
//
// # Paramètres
//
//   - ctx      : contexte de la requête, transmis au repository (annulation)
//   - sellerID : identifiant du vendeur, lu dans le JETON par le handler (jamais dans le corps)
//   - d        : les données du drop envoyées par le client
//
// # Retour
//
// Le drop créé avec son id, une *DropValidationError si une règle n'est pas respectée
// (le repository n'est alors pas appelé), ou l'erreur du repository.
func (s *DropService) Create(ctx context.Context, sellerID int64, d model.Drop) (model.Drop, error) {
	// Le client ne choisit ni l'id (attribué par la base) ni le vendeur (vient du jeton) :
	// on écrase ce qu'il aurait pu envoyer.
	d.ID = 0
	d.SellerID = sellerID

	if err := validateDrop(d); err != nil {
		return model.Drop{}, err
	}
	return s.repo.Create(ctx, d)
}
