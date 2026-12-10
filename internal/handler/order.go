// order.go (handler) : routes HTTP des commandes, qui traduisent les requêtes en appels au service.

package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"dropzone/internal/model"
	"dropzone/internal/repository"
)

// OrderService : ce dont le handler a besoin (le contrat), rien de plus.
// Déclarée ici (côté consommateur) pour pouvoir y brancher un faux service dans les tests.
type OrderService interface {
	// Reserve réserve une paire du drop pour l'acheteur.
	Reserve(ctx context.Context, dropID, buyerID int64) (model.Order, error)
}

// OrderHandler traduit les requêtes HTTP sur les commandes en appels au service.
type OrderHandler struct {
	service OrderService // l'INTERFACE, pas le service concret
}

// NewOrderHandler crée un handler branché sur le service donné.
//
// # Paramètres
//
//   - s : le service des commandes (le vrai en production, un faux dans les tests)
func NewOrderHandler(s OrderService) *OrderHandler {
	return &OrderHandler{service: s}
}

// Create répond à POST /drops/{id}/orders : l'acheteur connecté réserve une paire.
//
// Route réservée aux acheteurs : main.go l'entoure de RequireAuth et RequireRole.
// L'acheteur vient du jeton (contexte), jamais du corps de la requête : sinon
// n'importe qui pourrait commander au nom d'un autre.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (l'{id} du drop est dans l'URL)
//
// # Réponses
//
//   - 201 : la commande créée (statut reserved)
//   - 401 : aucun utilisateur dans le contexte (route non protégée par RequireAuth)
//   - 404 : identifiant de drop illisible (pas un nombre, ou ≤ 0) ou drop inexistant
//   - 409 : épuisé, pas encore ouvert, vente terminée ou déjà commandé
//   - 500 : le service a échoué
func (h *OrderHandler) Create(w http.ResponseWriter, r *http.Request) {
	// 1. Identité de l'acheteur, rangée dans le contexte par RequireAuth.
	// Le rôle ne nous sert pas ici (RequireRole l'a déjà vérifié) : on l'ignore avec _.
	userID, _, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentification requise")
		return
	}

	// 2. Identifiant du drop, lu dans l'URL. PathValue renvoie du TEXTE ("3") :
	// ParseInt le convertit en nombre (10 = base décimale, 64 = taille en bits).
	// Un identifiant illisible (« abc », 0, négatif) ne peut désigner aucun drop : on répond
	// 404, comme GET /drops/{id}. Le tableau du sujet ne liste que 404 et 409 pour cette route.
	dropID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || dropID <= 0 {
		writeError(w, http.StatusNotFound, "drop introuvable")
		return
	}

	// 3. Appel du service. r.Context() transmet l'annulation jusqu'à la base.
	order, err := h.service.Reserve(r.Context(), dropID, userID)
	if err != nil {
		writeOrderError(w, dropID, err)
		return
	}

	// 4. Succès : 201 Created avec la commande.
	writeJSON(w, http.StatusCreated, order)
}

// writeOrderError traduit une erreur de réservation en réponse HTTP.
// errors.Is retrouve l'erreur même si elle a été enveloppée avec %w.
//
// # Paramètres
//
//   - w      : la réponse HTTP à remplir
//   - dropID : le drop concerné, pour un message précis ("drop 3 : épuisé")
//   - err    : l'erreur renvoyée par le service
func writeOrderError(w http.ResponseWriter, dropID int64, err error) {
	switch {
	case errors.Is(err, repository.ErrDropNotFound):
		writeError(w, http.StatusNotFound, fmt.Sprintf("drop %d : introuvable", dropID))
	case errors.Is(err, repository.ErrSoldOut):
		writeError(w, http.StatusConflict, fmt.Sprintf("drop %d : épuisé", dropID))
	case errors.Is(err, repository.ErrNotOpenYet): // la vente n'a pas encore commencé
		writeError(w, http.StatusConflict, fmt.Sprintf("drop %d : pas encore ouvert", dropID))
	case errors.Is(err, repository.ErrDropClosed): // la vente est terminée
		writeError(w, http.StatusConflict, fmt.Sprintf("drop %d : vente terminée", dropID))
	case errors.Is(err, repository.ErrAlreadyOrdered): // cet acheteur a déjà une commande active
		writeError(w, http.StatusConflict, fmt.Sprintf("drop %d : vous avez déjà une commande active", dropID))
	default:
		// Message générique : le détail technique reste côté serveur.
		writeError(w, http.StatusInternalServerError, "erreur interne du serveur")
	}
}
