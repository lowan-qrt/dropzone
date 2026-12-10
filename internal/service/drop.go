// drop.go (service) : règles métier des drops, entre le handler et le repository.

package service

import (
	"context"
	"time" // ajouté : pour time.Now() dans GetByID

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

// GetByID renvoie le drop d'identifiant id et son statut, calculé à l'instant présent.
//
// # Paramètres
//
//   - ctx : contexte de la requête, transmis au repository (annulation)
//   - id  : identifiant du drop recherché
//
// # Retour
//
// Le drop et son statut, ou l'erreur du repository transmise telle quelle
// (ErrNotFound si le drop n'existe pas : le handler la traduit en 404).
func (s *DropService) GetByID(ctx context.Context, id int64) (model.Drop, model.DropStatus, error) {
	d, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return model.Drop{}, "", err
	}

	// TODO partie B : remplacer d.Stock par le stock disponible
	// (stock de départ moins les commandes actives), calculé côté commandes.
	remaining := d.Stock

	// Le statut est calculé à chaque lecture, jamais stocké (voir model.Drop.Status).
	return d, d.Status(time.Now(), remaining), nil
}
