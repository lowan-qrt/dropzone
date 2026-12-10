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
	ErrPaymentBusy         = errors.New("file de paiement saturée ou arrêtée")            // 503
	ErrNotDropSeller       = errors.New("ce drop n'appartient pas à ce vendeur")          // 403
)

// PaymentQueue : la file d'attente des paiements, vue par le service (le contrat, rien de plus).
// Déclarée ici, côté consommateur : le PaymentPool du paquet worker la satisfait sans que
// le service ne dépende du paquet worker, et les tests y branchent un faux.
type PaymentQueue interface {
	// Submit met la commande en file pour qu'un worker la paye. Elle ne bloque jamais :
	// elle renvoie false si la file est pleine ou arrêtée.
	Submit(orderID int64) bool
}

// ---------------------------------------------------------------------------
// 1. LA STRUCTURE : le repository (via son interface), la file de paiement et le verrou.
//    Il doit n'exister QU'UNE SEULE instance de ce service, créée dans main() :
//    le verrou ne protège que si tous les handlers partagent le même.
// ---------------------------------------------------------------------------

// OrderService porte les règles métier liées aux commandes.
type OrderService struct {
	orders   repository.OrderRepository // l'INTERFACE, pas l'implémentation SQLite
	payments PaymentQueue               // la file des paiements (le pool de workers)
	mu       sync.Mutex                 // verrou : une seule réservation à la fois dans ce programme
}

// ---------------------------------------------------------------------------
// 2. LE CONSTRUCTEUR
// ---------------------------------------------------------------------------

// NewOrderService crée le service des commandes.
//
// # Paramètres
//
//   - orders   : l'accès aux commandes (le vrai SQLite en production, un faux dans les tests)
//   - payments : la file des paiements (le PaymentPool en production). Peut valoir nil dans
//     les tests qui n'appellent jamais Pay.
//
// # Retour
//
// Un POINTEUR : le service contient un verrou, et copier un verrou le casse
// (go vet le signale). Tout le monde doit donc partager la même instance.
func NewOrderService(orders repository.OrderRepository, payments PaymentQueue) *OrderService {
	return &OrderService{orders: orders, payments: payments}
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

// Pay lance le paiement d'une commande : elle passe de « reserved » à « payment_pending »,
// puis un worker du pool la traitera plus tard (paid ou payment_failed). Pay ne l'attend pas :
// le handler répond 202 Accepted tout de suite.
//
// Même construction que Cancel : pas de verrou, une requête conditionnelle qui départage
// les appels simultanés (deux paiements, un paiement et une annulation, un paiement et
// l'expiration) : un seul gagne, les autres reçoivent un conflit.
//
// # Paramètres
//
//   - ctx     : contexte de la requête, transmis au repository (annulation)
//   - orderID : identifiant de la commande à payer
//   - buyerID : identifiant de l'acheteur qui paie (vient du jeton)
//
// # Retour
//
// La commande, au statut payment_pending, ou l'une de ces erreurs :
//   - repository.ErrNotFound : la commande n'existe pas (404)
//   - ErrNotOrderOwner : la commande est celle d'un autre acheteur (403)
//   - ErrOrderStatusConflict : elle n'est plus « reserved » (déjà en paiement, payée, expirée, annulée : 409)
//   - ErrPaymentBusy : la file de paiement est pleine ou arrêtée ; la commande reste « reserved » (503)
func (s *OrderService) Pay(ctx context.Context, orderID, buyerID int64) (model.Order, error) {
	// 1. La commande existe-t-elle ?
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return model.Order{}, err
	}

	// 2. Est-elle bien à cet acheteur (identité du jeton) ?
	if order.BuyerID != buyerID {
		return model.Order{}, ErrNotOrderOwner
	}

	// 3. reserved -> payment_pending, seulement si elle est TOUJOURS « reserved » à cet instant.
	modifiee, err := s.orders.UpdateStatus(ctx, orderID, model.StatusReserved, model.StatusPaymentPending)
	if err != nil {
		return model.Order{}, err
	}
	if !modifiee {
		return model.Order{}, ErrOrderStatusConflict
	}

	// 4. On met la commande dans la file des workers. Si la file refuse (pleine ou arrêtée),
	// on annule le passage en paiement : sans cela, la commande resterait « payment_pending »
	// pour toujours (aucun worker ne la prendrait, et l'expiration ne touche que « reserved »).
	if !s.payments.Submit(orderID) {
		if _, err := s.orders.UpdateStatus(ctx, orderID, model.StatusPaymentPending, model.StatusReserved); err != nil {
			return model.Order{}, err
		}
		return model.Order{}, ErrPaymentBusy
	}

	order.Status = model.StatusPaymentPending
	return order, nil
}

// Stats renvoie les statistiques d'un drop à son vendeur.
//
// L'ordre des vérifications compte : d'abord on lit (le drop existe-t-il ? sinon 404), ensuite
// seulement on compare le vendeur (403). Un autre vendeur ne voit donc jamais aucun chiffre.
//
// # Paramètres
//
//   - ctx      : contexte de la requête, transmis au repository (annulation)
//   - dropID   : identifiant du drop
//   - sellerID : identifiant du vendeur qui demande les statistiques (vient du jeton)
//
// # Retour
//
// Les statistiques, ou l'une de ces erreurs :
//   - repository.ErrDropNotFound : le drop n'existe pas (404)
//   - ErrNotDropSeller : le drop appartient à un autre vendeur (403)
func (s *OrderService) Stats(ctx context.Context, dropID, sellerID int64) (model.DropStats, error) {
	stats, err := s.orders.StatsByDrop(ctx, dropID)
	if err != nil {
		return model.DropStats{}, err
	}

	if stats.SellerID != sellerID {
		return model.DropStats{}, ErrNotDropSeller
	}
	return stats, nil
}

// Get renvoie une commande à son acheteur : le seul à pouvoir la lire.
//
// Pas de verrou ni de requête conditionnelle : c'est une simple lecture, qui ne modifie rien.
//
// # Paramètres
//
//   - ctx     : contexte de la requête, transmis au repository (annulation)
//   - orderID : identifiant de la commande demandée
//   - buyerID : identifiant de l'acheteur qui la demande (vient du jeton)
//
// # Retour
//
// La commande, ou l'une de ces erreurs :
//   - repository.ErrNotFound : la commande n'existe pas (404)
//   - ErrNotOrderOwner : la commande est celle d'un autre acheteur (403). Dans ce cas, aucune
//     donnée de la commande n'est renvoyée.
func (s *OrderService) Get(ctx context.Context, orderID, buyerID int64) (model.Order, error) {
	// 1. La commande existe-t-elle ? Sinon ErrNotFound est transmise telle quelle.
	order, err := s.orders.GetByID(ctx, orderID)
	if err != nil {
		return model.Order{}, err
	}

	// 2. Est-elle bien à cet acheteur ? On compare avec l'identité du JETON.
	if order.BuyerID != buyerID {
		return model.Order{}, ErrNotOrderOwner
	}
	return order, nil
}
