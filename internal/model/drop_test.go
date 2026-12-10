// drop_test.go (model) : tests du calcul du statut d'un drop.

package model

import (
	"testing"
	"time"
)

// TestDropStatus vérifie les 4 statuts et les cas limites (pile à l'ouverture, pile à la fermeture).
func TestDropStatus(t *testing.T) {
	// Une heure de référence fixe : le test donne toujours le même résultat.
	ouverture := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	d := Drop{OpensAt: ouverture, ClosesAt: ouverture.Add(time.Hour)}

	// Test en table : chaque ligne est un cas (comme dans le test du service d'authentification).
	cas := []struct {
		nom       string
		now       time.Time
		remaining int
		attendu   DropStatus
	}{
		{"avant l'ouverture", ouverture.Add(-time.Minute), 10, StatusUpcoming},
		{"pile à l'ouverture", ouverture, 10, StatusLive},
		{"pendant, avec stock", ouverture.Add(30 * time.Minute), 10, StatusLive},
		{"pendant, stock épuisé", ouverture.Add(30 * time.Minute), 0, StatusSoldOut},
		{"pile à la fermeture", ouverture.Add(time.Hour), 10, StatusClosed},
		{"après la fermeture, stock épuisé", ouverture.Add(2 * time.Hour), 0, StatusClosed},
	}

	for _, c := range cas {
		// t.Run donne un nom à chaque cas : en cas d'échec, on sait lequel a cassé.
		t.Run(c.nom, func(t *testing.T) {
			if got := d.Status(c.now, c.remaining); got != c.attendu {
				t.Errorf("attendu %q, obtenu %q", c.attendu, got)
			}
		})
	}
}
