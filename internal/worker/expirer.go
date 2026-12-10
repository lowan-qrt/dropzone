// expirer.go (worker) : goroutine de fond qui expire les réservations non payées (règle 4 du sujet).

package worker

import (
	"context"
	"log"
	"time"
)

// OrderExpirer : ce dont l'Expirer a besoin (le contrat), rien de plus.
// Déclarée ici (côté consommateur) : le repository SQLite la satisfait sans le savoir,
// et les tests peuvent y brancher un faux.
type OrderExpirer interface {
	// ExpireOlderThan expire les réservations créées avant cutoff et renvoie leur nombre.
	ExpireOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

// Expirer repasse régulièrement à « expired » les réservations non payées trop anciennes.
type Expirer struct {
	repo     OrderExpirer  // l'INTERFACE, pas l'implémentation SQLite
	ttl      time.Duration // durée de vie d'une réservation non payée (RESERVATION_TTL)
	interval time.Duration // délai entre deux passages
}

// NewExpirer crée l'expirer.
//
// # Paramètres
//
//   - repo     : l'accès aux commandes (le vrai repository, ou un faux dans les tests)
//   - ttl      : durée de vie d'une réservation non payée (cfg.ReservationTTL)
//   - interval : délai entre deux passages (1 seconde suffit pour la démo)
func NewExpirer(repo OrderExpirer, ttl, interval time.Duration) *Expirer {
	return &Expirer{repo: repo, ttl: ttl, interval: interval}
}

// Run boucle jusqu'à l'annulation de ctx : à chaque top d'horloge, elle expire les
// réservations trop anciennes. Elle BLOQUE : l'appelant la lance avec « go expirer.Run(ctx) ».
//
// # Paramètres
//
//   - ctx : contexte du programme ; son annulation (Ctrl+C) arrête la boucle proprement
func (e *Expirer) Run(ctx context.Context) {
	// Un ticker (« métronome ») envoie une valeur sur son canal C à intervalles réguliers.
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop() // libère le ticker à la sortie

	for {
		// select attend le PREMIER des événements qui arrive.
		select {
		case <-ctx.Done(): // le contexte est annulé (arrêt du programme) : on sort de la boucle
			return
		case <-ticker.C: // le délai est écoulé : un passage d'expiration
			e.expireOnce(ctx, time.Now())
		}
	}
}

// expireOnce fait un seul passage d'expiration.
// L'heure est un paramètre (comme pour Reserve) : les tests choisissent « maintenant »
// au lieu d'attendre réellement la fin du délai.
//
// # Paramètres
//
//   - ctx : contexte de la requête
//   - now : l'heure du passage
//
// # Retour
//
// Le nombre de réservations expirées, ou l'erreur du repository.
func (e *Expirer) expireOnce(ctx context.Context, now time.Time) (int64, error) {
	// Une réservation créée avant cutoff a dépassé sa durée de vie.
	cutoff := now.Add(-e.ttl)

	n, err := e.repo.ExpireOlderThan(ctx, cutoff)
	if err != nil {
		// Pas de return d'erreur vers l'extérieur dans Run : on journalise et on réessaiera.
		log.Printf("expiration : %v", err)
		return 0, err
	}
	if n > 0 {
		log.Printf("expiration : %d réservation(s) expirée(s)", n)
	}
	return n, nil
}
