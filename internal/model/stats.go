// stats.go (model) : statistiques d'un drop, vues par son vendeur (GET /drops/{id}/stats).

package model

// DropStats résume l'état des ventes d'un drop. Les montants sont en centimes.
type DropStats struct {
	// SellerID sert au service à vérifier que le demandeur est bien le vendeur du drop.
	// json:"-" : ce champ n'apparaît jamais dans la réponse.
	SellerID int64 `json:"-"`

	Stock          int `json:"stock"`           // nombre de paires au départ
	Reserved       int `json:"reserved"`        // commandes réservées, pas encore en paiement
	PaymentPending int `json:"payment_pending"` // commandes dont le paiement est en cours
	Paid           int `json:"paid"`            // commandes payées
	Remaining      int `json:"remaining"`       // paires encore disponibles : stock - réservées - en paiement - payées
	Revenue        int `json:"revenue"`         // chiffre d'affaires : prix du drop × commandes payées
}
