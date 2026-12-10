// status.go : type DropStatus et calcul du statut d'un drop selon l'heure et le stock restant
package model

import "time"

// DropStatus représente l'état d'un drop à un instant donné.
type DropStatus string

// Les 4 valeurs possibles, regroupées en constantes pour éviter les fautes de frappe.
const (
	StatusUpcoming DropStatus = "upcoming" // la vente n'a pas encore commencé
	StatusLive     DropStatus = "live"     // la vente est ouverte et il reste du stock
	StatusSoldOut  DropStatus = "sold_out" // la vente est ouverte mais le stock est épuisé
	StatusClosed   DropStatus = "closed"   // la vente est terminée
)

// ComputeStatus calcule le statut d'un drop.
// "now" est passé en paramètre au lieu d'appeler time.Now() ici :
// les tests choisissent ainsi l'heure et obtiennent un résultat prévisible.
// "remaining" est fourni par la partie B (stock initial - commandes actives).
func ComputeStatus(now, opensAt, closesAt time.Time, remaining int) DropStatus {
	// Avant l'ouverture : la vente n'a pas commencé.
	if now.Before(opensAt) {
		return StatusUpcoming
	}
	// À l'heure de fermeture ou après : la vente est terminée, quel que soit le stock.
	if !now.Before(closesAt) {
		return StatusClosed
	}
	// La vente est ouverte, mais il ne reste plus de paires.
	if remaining <= 0 {
		return StatusSoldOut
	}
	// La vente est ouverte et il reste du stock.
	return StatusLive
}
