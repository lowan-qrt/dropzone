// drop.go (service) : règles métier des drops, entre le handler et le repository.

package service

import (
	"context"

	"dropzone/internal/model"
	"dropzone/internal/repository"
)

// DropService porte les règles métier liées aux drops.
type DropService struct {
	repo repository.DropRepository // l'INTERFACE, pas l'implémentation SQLite
}

// NewDropService crée un service branché sur le repository donné.
//
// # Paramètres
//
//   - repo : l'accès aux drops (le vrai SQLite en production, un faux dans les tests)
func NewDropService(repo repository.DropRepository) *DropService {
	return &DropService{repo: repo}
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
