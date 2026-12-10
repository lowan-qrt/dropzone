// expirer_test.go (worker) : tests de l'expiration des réservations (règle 4 du sujet).

package worker

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"dropzone/internal/repository"
	"dropzone/internal/testutil"
)

// fakeExpirer est un faux repository : il compte les appels, sans base de données.
type fakeExpirer struct {
	appels atomic.Int64 // atomic : Run l'appelle depuis une autre goroutine que le test
}

// ExpireOlderThan satisfait l'interface OrderExpirer.
func (f *fakeExpirer) ExpireOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	f.appels.Add(1)
	return 0, nil
}

// TestExpirer_Run_ArretSurContexte vérifie que la boucle tourne régulièrement,
// puis s'arrête dès que le contexte est annulé (arrêt propre du programme).
func TestExpirer_Run_ArretSurContexte(t *testing.T) {
	repo := &fakeExpirer{}
	e := NewExpirer(repo, time.Minute, 10*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	fini := make(chan struct{}) // fermé quand Run est sorti
	go func() {
		e.Run(ctx)
		close(fini)
	}()

	time.Sleep(100 * time.Millisecond) // laisse passer plusieurs tops d'horloge
	cancel()

	select {
	case <-fini:
		// Run est bien sorti après l'annulation
	case <-time.After(time.Second):
		t.Fatal("Run ne s'arrête pas après l'annulation du contexte")
	}
	if repo.appels.Load() < 2 {
		t.Errorf("au moins 2 passages attendus, %d obtenu(s)", repo.appels.Load())
	}
}

// statutDe lit le statut de la commande de l'acheteur donné.
func statutDe(t *testing.T, db *sql.DB, acheteurID int64) string {
	t.Helper()

	var statut string
	err := db.QueryRow(`SELECT status FROM orders WHERE buyer_id = ?`, acheteurID).Scan(&statut)
	if err != nil {
		t.Fatalf("lecture du statut de l'acheteur %d : %v", acheteurID, err)
	}
	return statut
}

// TestExpirer_expireOnce vérifie, avec une vraie base, qu'une réservation non payée expire
// après sa durée de vie, qu'une commande payée n'est jamais touchée, et que la paire revient.
func TestExpirer_expireOnce(t *testing.T) {
	db := testutil.NewDB(t)
	repo := repository.NewSQLiteOrderRepository(db)
	ctx := context.Background()

	// Un vendeur (id 1), deux acheteurs (id 2 et 3) et un drop (id 1) de 5 paires.
	t0 := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)
	preparation := []string{
		`INSERT INTO users (email, password_hash, role) VALUES ('vendeur@test.fr', 'hash', 'seller')`,
		`INSERT INTO users (email, password_hash, role) VALUES ('a1@test.fr', 'hash', 'buyer')`,
		`INSERT INTO users (email, password_hash, role) VALUES ('a2@test.fr', 'hash', 'buyer')`,
		`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
		 VALUES ('Sneakers', 10000, 5, '2026-06-01T10:00:00Z', '2026-06-02T10:00:00Z', 1)`,
	}
	for _, q := range preparation {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("préparation : %v", err)
		}
	}

	// Les deux acheteurs réservent à t0 ; l'acheteur 3 paie ensuite (statut mis à la main).
	for _, acheteur := range []int64{2, 3} {
		if _, err := repo.Reserve(ctx, 1, acheteur, t0); err != nil {
			t.Fatalf("réservation de l'acheteur %d : %v", acheteur, err)
		}
	}
	if _, err := db.Exec(`UPDATE orders SET status = 'paid' WHERE buyer_id = 3`); err != nil {
		t.Fatalf("simulation du paiement : %v", err)
	}

	ttl := 30 * time.Second
	e := NewExpirer(repo, ttl, time.Second)

	// 15 s après la réservation : le délai de 30 s n'est pas écoulé, rien n'expire.
	if n, err := e.expireOnce(ctx, t0.Add(ttl/2)); err != nil || n != 0 {
		t.Fatalf("0 expiration attendue avant la fin du délai, %d obtenue (erreur : %v)", n, err)
	}

	// 31 s après : la réservation de l'acheteur 2 expire, pas la commande payée de l'acheteur 3.
	n, err := e.expireOnce(ctx, t0.Add(ttl+time.Second))
	if err != nil {
		t.Fatalf("expireOnce a renvoyé une erreur : %v", err)
	}
	if n != 1 {
		t.Errorf("1 expiration attendue, %d obtenue(s)", n)
	}
	if s := statutDe(t, db, 2); s != "expired" {
		t.Errorf("acheteur 2 : statut %q, « expired » attendu", s)
	}
	if s := statutDe(t, db, 3); s != "paid" {
		t.Errorf("acheteur 3 : statut %q, « paid » attendu (une commande payée n'expire jamais)", s)
	}

	// La paire est rendue : l'acheteur 2 peut réserver de nouveau (l'index unique ne bloque
	// plus, car sa commande expirée n'est plus « active »), et 2 commandes sont actives.
	if _, err := repo.Reserve(ctx, 1, 2, t0.Add(time.Minute)); err != nil {
		t.Errorf("l'acheteur 2 devrait pouvoir réserver de nouveau : %v", err)
	}
	if actives, err := repo.CountActive(ctx, 1); err != nil || actives != 2 {
		t.Errorf("2 commandes actives attendues, %d obtenue(s) (erreur : %v)", actives, err)
	}
}
