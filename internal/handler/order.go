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
	"dropzone/internal/service"
)

// OrderService : ce dont le handler a besoin (le contrat), rien de plus.
// Déclarée ici (côté consommateur) pour pouvoir y brancher un faux service dans les tests.
type OrderService interface {
	// Reserve réserve une paire du drop pour l'acheteur.
	Reserve(ctx context.Context, dropID, buyerID int64) (model.Order, error)
	// Get renvoie la commande de l'acheteur.
	Get(ctx context.Context, orderID, buyerID int64) (model.Order, error)
	// Cancel annule la commande de l'acheteur, tant qu'elle est encore « reserved ».
	Cancel(ctx context.Context, orderID, buyerID int64) (model.Order, error)
	// Pay lance le paiement de la commande (traité plus tard par un worker).
	Pay(ctx context.Context, orderID, buyerID int64) (model.Order, error)
	// Stats renvoie les statistiques d'un drop, à condition que sellerID en soit le vendeur.
	Stats(ctx context.Context, dropID, sellerID int64) (model.DropStats, error)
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

// Get répond à GET /orders/{id} : l'acheteur relit sa commande, par exemple pour savoir
// si son paiement (traité en arrière-plan) a abouti : paid, ou payment_failed.
//
// Route réservée aux acheteurs (RequireAuth et RequireRole dans main.go). Le service vérifie
// ensuite que la commande est bien celle de l'acheteur du jeton.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (l'{id} de la commande est dans l'URL)
//
// # Réponses
//
//   - 200 : la commande
//   - 401 : aucun utilisateur dans le contexte (route non protégée par RequireAuth)
//   - 403 : la commande appartient à un autre acheteur
//   - 404 : identifiant illisible (pas un nombre, ou ≤ 0) ou commande inexistante
//   - 500 : le service a échoué
func (h *OrderHandler) Get(w http.ResponseWriter, r *http.Request) {
	// 1. Identité de l'acheteur, rangée dans le contexte par RequireAuth.
	userID, _, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentification requise")
		return
	}

	// 2. Identifiant de la commande, lu dans l'URL (illisible : 404, comme pour les drops).
	orderID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || orderID <= 0 {
		writeError(w, http.StatusNotFound, "commande introuvable")
		return
	}

	// 3. Appel du service : le contexte de la requête, la commande demandée, puis l'acheteur du jeton.
	order, err := h.service.Get(r.Context(), orderID, userID)
	if err != nil {
		writeOrderActionError(w, orderID, err)
		return
	}

	// 4. Succès : 200 avec la commande.
	writeJSON(w, http.StatusOK, order)
}

// Cancel répond à POST /orders/{id}/cancel : l'acheteur annule sa commande « reserved ».
//
// Route réservée aux acheteurs (RequireAuth et RequireRole dans main.go). Le service vérifie
// ensuite que la commande est bien celle de l'acheteur du jeton.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (l'{id} de la commande est dans l'URL)
//
// # Réponses
//
//   - 200 : la commande annulée (statut cancelled)
//   - 401 : aucun utilisateur dans le contexte (route non protégée par RequireAuth)
//   - 403 : la commande appartient à un autre acheteur
//   - 404 : identifiant illisible (pas un nombre, ou ≤ 0) ou commande inexistante
//   - 409 : la commande n'est plus « reserved » (payée, expirée ou déjà annulée)
//   - 500 : le service a échoué
func (h *OrderHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	// 1. Identité de l'acheteur, rangée dans le contexte par RequireAuth.
	userID, _, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentification requise")
		return
	}

	// 2. Identifiant de la commande, lu dans l'URL (illisible : 404, comme pour les drops).
	orderID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || orderID <= 0 {
		writeError(w, http.StatusNotFound, "commande introuvable")
		return
	}

	// 3. Appel du service.
	order, err := h.service.Cancel(r.Context(), orderID, userID)
	if err != nil {
		writeOrderActionError(w, orderID, err)
		return
	}

	// 4. Succès : 200 avec la commande annulée.
	writeJSON(w, http.StatusOK, order)
}

// Pay répond à POST /orders/{id}/pay : l'acheteur lance le paiement de sa commande « reserved ».
//
// La réponse est 202 Accepted (« j'ai pris ta demande, ce n'est pas fini ») : le paiement
// lui-même est simulé plus tard par un worker, qui passera la commande à paid ou payment_failed.
// Pour connaître le résultat, l'acheteur relit sa commande (GET /orders/{id}, étape B3b).
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (l'{id} de la commande est dans l'URL)
//
// # Réponses
//
//   - 202 : demande acceptée ; la commande est au statut payment_pending
//   - 401 : aucun utilisateur dans le contexte (route non protégée par RequireAuth)
//   - 403 : la commande appartient à un autre acheteur
//   - 404 : identifiant illisible (pas un nombre, ou ≤ 0) ou commande inexistante
//   - 409 : la commande n'est plus « reserved » (déjà en paiement, payée, expirée ou annulée)
//   - 500 : le service a échoué
//   - 503 : la file de paiement est saturée ; la commande reste « reserved », on peut réessayer
func (h *OrderHandler) Pay(w http.ResponseWriter, r *http.Request) {
	// 1. Identité de l'acheteur, rangée dans le contexte par RequireAuth.
	userID, _, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentification requise")
		return
	}

	// 2. Identifiant de la commande, lu dans l'URL (illisible : 404, comme pour les drops).
	orderID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || orderID <= 0 {
		writeError(w, http.StatusNotFound, "commande introuvable")
		return
	}

	// 3. Appel du service.
	order, err := h.service.Pay(r.Context(), orderID, userID)
	if err != nil {
		writeOrderActionError(w, orderID, err)
		return
	}

	// 4. Succès : 202 Accepted avec la commande (statut payment_pending).
	writeJSON(w, http.StatusAccepted, order)
}

// DropStats répond à GET /drops/{id}/stats : les chiffres d'un drop, pour son vendeur seulement.
//
// Route réservée aux vendeurs (RequireAuth et RequireRole dans main.go). Le service vérifie
// ensuite que le drop est bien celui du vendeur du jeton : un vendeur ne voit pas les ventes d'un autre.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (l'{id} du drop est dans l'URL)
//
// # Réponses
//
//   - 200 : stock, reserved, payment_pending, paid, remaining, revenue (en centimes)
//   - 401 : aucun utilisateur dans le contexte (route non protégée par RequireAuth)
//   - 403 : le drop appartient à un autre vendeur
//   - 404 : identifiant illisible (pas un nombre, ou ≤ 0) ou drop inexistant
//   - 500 : le service a échoué
func (h *OrderHandler) DropStats(w http.ResponseWriter, r *http.Request) {
	// 1. Identité du vendeur, rangée dans le contexte par RequireAuth.
	userID, _, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentification requise")
		return
	}

	// 2. Identifiant du drop, lu dans l'URL (illisible : 404, comme pour GET /drops/{id}).
	dropID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || dropID <= 0 {
		writeError(w, http.StatusNotFound, "drop introuvable")
		return
	}

	// 3. Appel du service, puis traduction de ses erreurs en codes HTTP.
	stats, err := h.service.Stats(r.Context(), dropID, userID)
	switch {
	case errors.Is(err, repository.ErrDropNotFound):
		writeError(w, http.StatusNotFound, fmt.Sprintf("drop %d : introuvable", dropID))
		return
	case errors.Is(err, service.ErrNotDropSeller):
		writeError(w, http.StatusForbidden, fmt.Sprintf("drop %d : il n'est pas à vous", dropID))
		return
	case err != nil:
		// Message générique : le détail technique reste côté serveur.
		writeError(w, http.StatusInternalServerError, "erreur interne du serveur")
		return
	}

	// 4. Succès : 200 avec les statistiques.
	writeJSON(w, http.StatusOK, stats)
}

// writeOrderActionError traduit une erreur d'action sur une commande existante (annuler,
// payer) en réponse HTTP. errors.Is retrouve l'erreur même si elle est enveloppée.
//
// # Paramètres
//
//   - w       : la réponse HTTP à remplir
//   - orderID : la commande concernée, pour un message précis
//   - err     : l'erreur renvoyée par le service
func writeOrderActionError(w http.ResponseWriter, orderID int64, err error) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		writeError(w, http.StatusNotFound, fmt.Sprintf("commande %d : introuvable", orderID))
	case errors.Is(err, service.ErrNotOrderOwner): // la commande d'un autre acheteur
		writeError(w, http.StatusForbidden, fmt.Sprintf("commande %d : elle n'est pas à vous", orderID))
	case errors.Is(err, service.ErrOrderStatusConflict): // la commande n'est plus dans un statut qui permet l'action
		writeError(w, http.StatusConflict, fmt.Sprintf("commande %d : statut incompatible", orderID))
	case errors.Is(err, service.ErrPaymentBusy): // la file de paiement est pleine : l'acheteur peut réessayer
		writeError(w, http.StatusServiceUnavailable, "service de paiement saturé, réessayez dans un instant")
	default:
		// Message générique : le détail technique reste côté serveur.
		writeError(w, http.StatusInternalServerError, "erreur interne du serveur")
	}
}
