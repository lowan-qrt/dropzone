// status_test.go : tests table-driven de ComputeStatus, dont le cas limite à l'heure de fermeture
package model

import (
	"testing"
	"time"
)

func TestComputeStatus(t *testing.T) {
	// Repères fixes : ouverture à 10h, fermeture à 12h (UTC pour éviter les surprises de fuseau).
	opens := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	closes := opens.Add(2 * time.Hour)

	// Chaque ligne est un cas de test : une heure, un stock restant et le statut attendu.
	tests := []struct {
		name      string     // nom affiché en cas d'échec
		now       time.Time  // heure simulée
		remaining int        // stock restant simulé
		want      DropStatus // statut attendu
	}{
		{"avant ouverture", opens.Add(-time.Minute), 10, StatusUpcoming},
		{"pendant, stock dispo", opens.Add(time.Minute), 10, StatusLive},
		{"pendant, stock vide", opens.Add(time.Minute), 0, StatusSoldOut},
		{"pile à la fermeture", closes, 10, StatusClosed},
	}

	for _, tt := range tests {
		// t.Run crée un sous-test nommé : en cas d'échec, on voit quel cas a échoué.
		t.Run(tt.name, func(t *testing.T) {
			got := ComputeStatus(tt.now, opens, closes, tt.remaining)
			if got != tt.want {
				// %q affiche la valeur entre guillemets, c'est plus lisible pour des chaînes.
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
