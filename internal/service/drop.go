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
func NewDropService(repo repository.DropRepository) *DropService {
	return &DropService{repo: repo}
}

// List renvoie les drops, du plus récent au plus ancien.
func (s *DropService) List(ctx context.Context) ([]model.Drop, error) {
	return s.repo.List(ctx)
}
