// drop.go (handler) : routes HTTP des drops, qui traduisent les requêtes en appels au service.

package handler

import (
	"context"
	"net/http"

	"dropzone/internal/model"
)

// DropService : ce dont le handler a besoin (le contrat), rien de plus.
// Déclarée ici (côté consommateur) pour pouvoir y brancher un faux service dans les tests.
type DropService interface {
	// List renvoie les drops, du plus récent au plus ancien.
	List(ctx context.Context) ([]model.Drop, error)
}

// DropHandler traduit les requêtes HTTP sur les drops en appels au service.
type DropHandler struct {
	service DropService // l'INTERFACE, pas le service concret
}

// NewDropHandler crée un handler branché sur le service donné.
//
// # Paramètres
//
//   - s : le service des drops (le vrai en production, un faux dans les tests)
func NewDropHandler(s DropService) *DropHandler {
	return &DropHandler{
		service: s,
	}
}

// List répond à GET /drops avec la liste des drops en JSON.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (on y lit le contexte d'annulation)
//
// # Réponses
//
//   - 200 : la liste des drops (jamais null : [] si aucun drop)
//   - 500 : le service a échoué
func (h *DropHandler) List(w http.ResponseWriter, r *http.Request) {
	// 1. On appelle le service. r.Context() transmet l'annulation :
	//    si le client coupe la connexion, la requête SQL s'arrête.
	drops, err := h.service.List(r.Context())
	if err != nil {
		// Erreur serveur : code 500 + message pour le client
		writeError(w, http.StatusInternalServerError, "impossible de lister les drops")
		return
	}

	// 2. Succès : on répond 200 avec la liste
	writeJSON(w, http.StatusOK, drops)
}

// GetByID répond à GET /drops/{id}.
// Provisoire : renvoie toujours 404 tant que le repository n'a pas de méthode GetByID.
//
// # Paramètres
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (contiendra l'{id} à lire)
func (h *DropHandler) GetByID(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "The requested drop was not found")
}
