// order.go : structure Order et statuts du cycle de vie d'une commande.

package model

import "time"

// OrderStatus représente l'état d'une commande dans son cycle de vie.
type OrderStatus string

const (
	StatusReserved       OrderStatus = "reserved"        // paire réservée, en attente de paiement
	StatusPaymentPending OrderStatus = "payment_pending" // paiement en cours de traitement par un worker
	StatusPaid           OrderStatus = "paid"            // paiement accepté
	StatusPaymentFailed  OrderStatus = "payment_failed"  // paiement refusé, la paire retourne au stock
	StatusExpired        OrderStatus = "expired"         // réservation non payée à temps, la paire retourne au stock
	StatusCancelled      OrderStatus = "cancelled"       // annulée par l'acheteur, la paire retourne au stock
)

// Order représente la commande d'une paire par un acheteur sur un drop.
type Order struct {
	ID         int64       `json:"id"`          // identifiant unique, attribué par la base
	DropID     int64       `json:"drop_id"`     // drop commandé
	BuyerID    int64       `json:"buyer_id"`    // acheteur qui a passé la commande
	Status     OrderStatus `json:"status"`      // état dans le cycle de vie
	ReservedAt time.Time   `json:"reserved_at"` // date de réservation
	PaidAt     *time.Time  `json:"paid_at"`     // date de paiement, nil tant que non payée
}
