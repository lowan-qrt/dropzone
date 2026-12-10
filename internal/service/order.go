// order.go (service) : règles métier des commandes ; le verrou qui protège le stock dans le code.

package service

import (
	"context"
	"sync"
	"time"

	"dropzone/internal/model"
	"dropzone/internal/repository"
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
