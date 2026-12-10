// drop.go (handler) : routes HTTP des drops, qui traduisent les requêtes en appels au service.

package handler

import (
	"context"
	"errors" // ajouté : pour errors.Is (reconnaître ErrNotFound)
	"net/http"
	"strconv" // ajouté : pour convertir l'id de l'URL (texte) en nombre

	"dropzone/internal/model"
	"dropzone/internal/repository" // ajouté : pour repository.ErrNotFound
)

// DropService : ce dont le handler a besoin (le contrat), rien de plus.
// Déclarée ici (côté consommateur) pour pouvoir y brancher un faux service dans les tests.
type DropService interface {
	// List renvoie les drops, du plus récent au plus ancien.
	List(ctx context.Context) ([]model.Drop, error)
	// GetByID renvoie le drop d'identifiant id et son statut calculé.
	GetByID(ctx context.Context, id int64) (model.Drop, model.DropStatus, error)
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
	//  1. On appelle le service. r.Context() transmet l'annulation :
	//     si le client coupe la connexion, la requête SQL s'arrête.
	drops, err := h.service.List(r.Context())
	if err != nil {
		// Erreur serveur : code 500 + message pour le client
		writeError(w, http.StatusInternalServerError, "impossible de lister les drops")
		return
	}

	// 2. Succès : on répond 200 avec la liste
	writeJSON(w, http.StatusOK, drops)
}

// GetByID répond à GET /drops/{id} avec le drop et son statut calculé.
//
// # Paramètres
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (contient l'{id} à lire)
//
// # Réponses
//
//   - 200 : le drop, avec son champ "status"
//   - 404 : id invalide (pas un nombre, ou ≤ 0) ou drop inexistant
//   - 500 : le service a échoué (message générique, aucun détail interne)
func (h *DropHandler) GetByID(w http.ResponseWriter, r *http.Request) {
	//  1. Lecture de l'id dans l'URL ("/drops/12" → "12"), puis conversion en nombre.
	//     Un id invalide est traité comme un drop introuvable : 404, comme le demande le guide.
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "The requested drop was not found")
		return
	}

	// 2. Appel au service.
	d, status, err := h.service.GetByID(r.Context(), id)
	if errors.Is(err, repository.ErrNotFound) {
		writeError(w, http.StatusNotFound, "The requested drop was not found")
		return
	}
	if err != nil {
		// Message générique : on n'envoie jamais err.Error() au client (détails de la base).
		writeError(w, http.StatusInternalServerError, "impossible de lire le drop")
		return
	}

	//  3. Succès : le drop et son statut dans un seul objet JSON.
	//     model.Drop est "intégré" : ses champs (id, product…) restent au premier niveau,
	//     et on y ajoute "status".
	writeJSON(w, http.StatusOK, struct {
		model.Drop
		Status model.DropStatus `json:"status"`
	}{d, status})
}
