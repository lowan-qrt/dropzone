// drop.go (service) : règles métier des drops, entre le handler et le repository.

package service

import (
	"context"
	"fmt"  // ajouté : pour envelopper l'erreur de comptage des commandes
	"time" // pour time.Now() dans GetByID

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
