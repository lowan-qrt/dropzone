// payment_test.go (worker) : tests du pool de paiement (règle 5 du sujet).

package worker

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dropzone/internal/model"
	"dropzone/internal/repository"
	"dropzone/internal/testutil"
)

// fakeStore est un faux repository de paiement : il retient les commandes payées et refusées.
// Le mutex protège les listes : les workers l'appellent depuis plusieurs goroutines.
type fakeStore struct {
	mu       sync.Mutex
	payees   []int64
	refusees []int64
}

// MarkPaid satisfait l'interface OrderPayer.
func (f *fakeStore) MarkPaid(ctx context.Context, id int64, paidAt time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.payees = append(f.payees, id)
	return true, nil
}

// UpdateStatus satisfait l'interface OrderPayer.
func (f *fakeStore) UpdateStatus(ctx context.Context, id int64, from, to model.OrderStatus) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if to == model.StatusPaymentFailed {
		f.refusees = append(f.refusees, id)
	}
	return true, nil
}

// bilan renvoie le nombre de commandes payées et refusées.
func (f *fakeStore) bilan() (payees, refusees int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.payees), len(f.refusees)
}

// poolRapide crée un pool dont les paiements sont instantanés, avec un refus fixe
// (toujours ou jamais) au lieu du hasard : les tests sont ainsi déterministes.
func poolRapide(workers int, store OrderPayer, refus bool) *PaymentPool {
	p := NewPaymentPool(workers, store)
	p.pause = func() time.Duration { return 0 }
	p.refuse = func() bool { return refus }
	return p
}

// TestPaymentPool_TraiteTout vérifie que 50 commandes soumises sont toutes traitées,
// payées si le paiement est accepté, passées à payment_failed s'il est refusé.
func TestPaymentPool_TraiteTout(t *testing.T) {
	cas := []struct {
		nom              string
		refus            bool
		payees, refusees int
	}{
		{"paiements acceptés", false, 50, 0},
		{"paiements refusés", true, 0, 50},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			store := &fakeStore{}
			pool := poolRapide(4, store, c.refus)
			pool.Start(context.Background())

			for id := int64(1); id <= 50; id++ {
				if !pool.Submit(id) {
					t.Fatalf("la commande %d aurait dû être acceptée", id)
				}
			}
			pool.Stop() // attend la fin de tous les workers

			if payees, refusees := store.bilan(); payees != c.payees || refusees != c.refusees {
				t.Errorf("%d payées / %d refusées attendues, %d / %d obtenues", c.payees, c.refusees, payees, refusees)
			}
		})
	}
}

// TestPaymentPool_Stop_AttendLesPaiementsEnCours vérifie la réponse à « que devient un
// paiement en cours à l'arrêt ? » : Stop ne rend la main qu'après la fin de TOUS les
// paiements déjà soumis, même ceux qui n'avaient pas encore commencé.
func TestPaymentPool_Stop_AttendLesPaiementsEnCours(t *testing.T) {
	store := &fakeStore{}
	pool := poolRapide(2, store, false)
	pool.pause = func() time.Duration { return 50 * time.Millisecond } // chaque paiement dure
	pool.Start(context.Background())

	for id := int64(1); id <= 6; id++ { // 6 paiements pour 2 workers : 3 tours de 50 ms
		pool.Submit(id)
	}
	pool.Stop()

	// Immédiatement après Stop : tout est terminé, rien ne s'est perdu.
	if payees, _ := store.bilan(); payees != 6 {
		t.Errorf("6 paiements terminés attendus à la fin de Stop, %d obtenu(s)", payees)
	}
}

// TestPaymentPool_Stop_Idempotent_SubmitRefuse vérifie qu'après l'arrêt, Submit refuse
// (sans paniquer : envoyer sur un channel fermé ferait planter le programme) et qu'un
// deuxième Stop est sans danger.
func TestPaymentPool_Stop_Idempotent_SubmitRefuse(t *testing.T) {
	pool := poolRapide(2, &fakeStore{}, false)
	pool.Start(context.Background())

	pool.Stop()
	pool.Stop() // 2e appel : ne doit ni paniquer ni bloquer

	if pool.Submit(1) {
		t.Error("Submit doit refuser une commande une fois le pool arrêté")
	}
}

// TestPaymentPool_Submit_FilePleine vérifie que Submit ne bloque jamais : quand le tampon
// est plein (aucun worker ne le vide ici), il refuse au lieu d'attendre.
func TestPaymentPool_Submit_FilePleine(t *testing.T) {
	pool := poolRapide(1, &fakeStore{}, false) // jamais démarré : personne ne vide la file

	for id := int64(1); id <= jobsBuffer; id++ {
		if !pool.Submit(id) {
			t.Fatalf("la commande %d aurait dû tenir dans le tampon de %d", id, jobsBuffer)
		}
	}

	fini := make(chan bool)
	go func() { fini <- pool.Submit(jobsBuffer + 1) }()

	select {
	case accepte := <-fini:
		if accepte {
			t.Error("la file est pleine : Submit doit refuser")
		}
	case <-time.After(time.Second):
		t.Fatal("Submit a bloqué sur une file pleine")
	}
}

// TestPaymentPool_SubmitConcurrents vérifie, avec -race, que de nombreuses goroutines
// peuvent soumettre en même temps pendant que les workers travaillent, sans perte.
func TestPaymentPool_SubmitConcurrents(t *testing.T) {
	const soumissions = 200

	store := &fakeStore{}
	pool := poolRapide(8, store, false)
	pool.Start(context.Background())

	var acceptees atomic.Int64
	var wg sync.WaitGroup
	for id := int64(1); id <= soumissions; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Si la file est momentanément pleine, on réessaie : c'est ce que ferait un client (503).
			for !pool.Submit(id) {
				time.Sleep(time.Millisecond)
			}
			acceptees.Add(1)
		}()
	}
	wg.Wait()
	pool.Stop()

	if payees, _ := store.bilan(); acceptees.Load() != soumissions || payees != soumissions {
		t.Errorf("%d commandes acceptées et payées attendues, %d acceptées / %d payées",
			soumissions, acceptees.Load(), payees)
	}
}

// TestPaymentPool_VraieBase vérifie, avec une vraie base, le résultat d'un paiement accepté
// (paid avec sa date) et d'un paiement refusé (payment_failed, la paire est rendue).
func TestPaymentPool_VraieBase(t *testing.T) {
	db := testutil.NewDB(t)
	repo := repository.NewSQLiteOrderRepository(db)
	ctx := context.Background()

	// Un vendeur (id 1), deux acheteurs (id 2 et 3), un drop (id 1) d'une seule paire.
	preparation := []string{
		`INSERT INTO users (email, password_hash, role) VALUES ('vendeur@test.fr', 'hash', 'seller')`,
		`INSERT INTO users (email, password_hash, role) VALUES ('a1@test.fr', 'hash', 'buyer')`,
		`INSERT INTO users (email, password_hash, role) VALUES ('a2@test.fr', 'hash', 'buyer')`,
		`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
		 VALUES ('Sneakers', 10000, 1, '2020-01-01T00:00:00Z', '2099-01-01T00:00:00Z', 1)`,
	}
	for _, q := range preparation {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("préparation : %v", err)
		}
	}

	// payer réserve la paire pour l'acheteur, la passe en payment_pending (comme le service),
	// la soumet au pool, puis attend la fin avec Stop.
	payer := func(acheteur int64, refus bool) model.Order {
		order, err := repo.Reserve(ctx, 1, acheteur, time.Now())
		if err != nil {
			t.Fatalf("réservation de l'acheteur %d : %v", acheteur, err)
		}
		if modifiee, err := repo.UpdateStatus(ctx, order.ID, model.StatusReserved, model.StatusPaymentPending); err != nil || !modifiee {
			t.Fatalf("passage en paiement : %v (modifiée : %v)", err, modifiee)
		}
		pool := poolRapide(1, repo, refus)
		pool.Start(ctx)
		if !pool.Submit(order.ID) {
			t.Fatal("Submit a refusé la commande")
		}
		pool.Stop()

		lue, err := repo.GetByID(ctx, order.ID)
		if err != nil {
			t.Fatalf("lecture : %v", err)
		}
		return lue
	}

	// 1. Paiement REFUSÉ : payment_failed, et la paire est de nouveau disponible.
	refusee := payer(2, true)
	if refusee.Status != model.StatusPaymentFailed || refusee.PaidAt != nil {
		t.Errorf("payment_failed sans date attendu, obtenu %q (PaidAt : %v)", refusee.Status, refusee.PaidAt)
	}
	if actives, err := repo.CountActive(ctx, 1); err != nil || actives != 0 {
		t.Errorf("la paire aurait dû être rendue : %d active(s) (erreur : %v)", actives, err)
	}

	// 2. L'acheteur 3 prend la paire rendue, et son paiement est ACCEPTÉ : paid, avec sa date.
	acceptee := payer(3, false)
	if acceptee.Status != model.StatusPaid || acceptee.PaidAt == nil {
		t.Errorf("paid avec une date attendu, obtenu %q (PaidAt : %v)", acceptee.Status, acceptee.PaidAt)
	}
	if actives, err := repo.CountActive(ctx, 1); err != nil || actives != 1 {
		t.Errorf("la paire payée reste occupée : 1 active attendue, %d obtenue(s) (erreur : %v)", actives, err)
	}
}
