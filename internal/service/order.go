// order.go (service) : règles métier des commandes ; le verrou qui protège le stock dans le code.

package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"dropzone/internal/model"
	"dropzone/internal/repository"
)

// ---------------------------------------------------------------------------
// 0. LES ERREURS : les refus propres au service (règles métier sur une commande existante).
//    Le handler les reconnaît avec errors.Is et choisit le code HTTP.
// ---------------------------------------------------------------------------

// Erreurs métier des actions sur une commande (annuler, payer).
var (
	ErrNotOrderOwner       = errors.New("cette commande n'appartient pas à cet acheteur") // 403
	ErrOrderStatusConflict = errors.New("statut de la commande incompatible")             // 409
)

// ---------------------------------------------------------------------------
// 1. LA STRUCTURE : le repository (via son interface) et le verrou.
//    Il doit n'exister QU'UNE SEULE instance de ce service, créée dans main() :
//    le verrou ne protège que si tous les handlers partagent le même.
// ---------------------------------------------------------------------------

// OrderService porte les règles métier liées aux commandes.
type OrderService struct {
	orders repository.OrderRepository // l'INTERFACE, pas l'implémentation SQLite
	mu     sync.Mutex                 // verrou : une seule réservation à la fois dans ce programme
}

// ---------------------------------------------------------------------------
// 2. LE CONSTRUCTEUR
// ---------------------------------------------------------------------------

// NewOrderService crée le service des commandes.
//
// # Paramètres
//
//   - orders : l'accès aux commandes (le vrai SQLite en production, un faux dans les tests)
//
// # Retour
//
// Un POINTEUR : le service contient un verrou, et copier un verrou le casse
// (go vet le signale). Tout le monde doit donc partager la même instance.
func NewOrderService(orders repository.OrderRepository) *OrderService {
	return &OrderService{orders: orders}
}

// ---------------------------------------------------------------------------
// 3. LES MÉTHODES
// ---------------------------------------------------------------------------

// Reserve réserve une paire pour l'acheteur, une réservation à la fois.
//
// Double protection contre la survente (exigée par le sujet) :
//   - dans le code : ce verrou (sync.Mutex) fait attendre les réservations les unes
//     derrière les autres, donc « compter les commandes puis insérer » n'est jamais
//     entrecoupé par une autre réservation du même programme ;
//   - en base : la transaction et l'index unique de database.go.
//
// # Paramètres
//
//   - ctx     : contexte de la requête, transmis au repository (annulation)
//   - dropID  : identifiant du drop commandé
//   - buyerID : identifiant de l'acheteur (vient du jeton, jamais de la requête)
//
// # Retour
//
// La commande créée, ou l'erreur du repository transmise telle quelle
// (ErrSoldOut, ErrAlreadyOrdered, etc.) : c'est le handler qui choisira le code HTTP.
func (s *OrderService) Reserve(ctx context.Context, dropID, buyerID int64) (model.Order, error) {
	// Lock bloque tant qu'une autre goroutine tient le verrou.
	s.mu.Lock()
	// defer garantit la libération du verrou à la sortie, même en cas d'erreur.
	// Un verrou oublié bloquerait toutes les réservations suivantes.
	defer s.mu.Unlock()

	// L'heure réelle est prise ici, dans le service : le repository la reçoit en paramètre.
	return s.orders.Reserve(ctx, dropID, buyerID, time.Now())
}

// Cancel annule la commande d'un acheteur, tant qu'elle est encore « reserved ».
// La paire retourne alors au stock (cancelled n'est pas un statut actif).
//
// Pas de verrou ici (contrairement à Reserve) : annuler ne peut jamais provoquer de survente,
// et la requête conditionnelle du repository suffit à départager deux annulations simultanées.
//
// # Paramètres
//
//   - ctx     : contexte de la requête, transmis au repository (annulation)
//   - orderID : identifiant de la commande à annuler
//   - buyerID : identifiant de l'acheteur qui demande l'annulation (vient du jeton)
//
// # Retour
//
// La commande annulée, ou l'une de ces erreurs :
//   - repository.ErrNotFound : la commande n'existe pas (404)
//   - ErrNotOrderOwner : la commande est celle d'un autre acheteur (403)
//   - ErrOrderStatusConflict : elle n'est plus « reserved » (payée, expirée, déjà annulée : 409)
func (s *OrderService) Cancel(ctx context.Context, orderID, buyerID int64) (model.Order, error) {
	// 1. La commande existe-t-elle ? Sinon ErrNotFound est transmise telle quelle.
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return model.Order{}, err
	}

	// 2. Est-elle bien à cet acheteur ? On compare avec l'identité du JETON, pas celle d'une requête.
	if order.BuyerID != buyerID {
		return model.Order{}, ErrNotOrderOwner
	}

	// 3. Annulation CONDITIONNELLE : reserved devient cancelled, seulement si elle est
	// TOUJOURS « reserved » à cet instant (elle a pu expirer ou être payée depuis la lecture).
	modifiee, err := s.orders.UpdateStatus(ctx, orderID, model.StatusReserved, model.StatusCancelled)
	if err != nil {
		return model.Order{}, err
	}
	if !modifiee {
		return model.Order{}, ErrOrderStatusConflict
	}

	order.Status = model.StatusCancelled
	return order, nil
}
