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

// DropStatus est l'état d'un drop à un instant donné. Il n'est jamais stocké en base :
// on le calcule à chaque lecture, sinon il deviendrait faux dès que l'heure tourne.
type DropStatus string

// Les 4 statuts possibles, avec les valeurs JSON imposées par le sujet.
const (
	StatusUpcoming DropStatus = "upcoming" // la vente n'a pas encore commencé
	StatusLive     DropStatus = "live"     // la vente est ouverte et il reste du stock
	StatusSoldOut  DropStatus = "sold_out" // la vente est ouverte mais le stock est épuisé
	StatusClosed   DropStatus = "closed"   // l'heure de fermeture est passée
)

// Status calcule le statut du drop à l'instant now.
// now est un paramètre (et non time.Now()) pour pouvoir tester chaque cas sans attendre.
// remaining est le stock restant (stock de départ moins les commandes actives),
// calculé par l'appelant : le modèle ne connaît pas les commandes.
func (d Drop) Status(now time.Time, remaining int) DropStatus {
	// Avant l'ouverture : la vente n'a pas commencé.
	if now.Before(d.OpensAt) {
		return StatusUpcoming
	}
	// À partir de la fermeture (heure de fermeture incluse) : la vente est finie.
	if !now.Before(d.ClosesAt) {
		return StatusClosed
	}
	// Pendant la vente : tout dépend du stock restant.
	if remaining <= 0 {
		return StatusSoldOut
	}
	return StatusLive
}
