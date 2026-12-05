// drop.go (model) : structure Drop, une vente flash.

package model

import "time"

// Drop représente une vente flash d'un produit en quantité limitée.
type Drop struct {
	ID          int64     `json:"id"`          // identifiant unique, attribué par la base
	Product     string    `json:"product"`     // nom du produit
	Description string    `json:"description"` // description du produit
	Price       int       `json:"price"`       // prix en centimes (évite les erreurs d'arrondi des décimaux)
	Stock       int       `json:"stock"`       // nombre de paires disponibles au départ
	OpensAt     time.Time `json:"opens_at"`    // date et heure d'ouverture de la vente
	ClosesAt    time.Time `json:"closes_at"`   // date et heure de fin de la vente
	SellerID    int64     `json:"seller_id"`   // identifiant du vendeur qui a créé le drop
}
