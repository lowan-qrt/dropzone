// order_concurrency_test.go (service) : preuve qu'il n'y a jamais de survente, même avec
// des centaines de réservations simultanées (règles 1 et 2 du sujet). À lancer avec -race.

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dropzone/internal/repository"
	"dropzone/internal/testutil"
)

// bilan résume une ruée : combien de réservations pour chaque type de réponse.
type bilan struct {
	reussies       int64 // commandes acceptées
	epuisees       int64 // refusées : plus de paire (ErrSoldOut)
	dejaCommandees int64 // refusées : l'acheteur avait déjà une commande (ErrAlreadyOrdered)
	autres         int64 // toute autre erreur : doit toujours rester à 0
}

// seedConcurrence prépare la base : un vendeur, nbAcheteurs acheteurs et un drop (id 1)
// de « stock » paires, ouvert depuis une heure (le service utilise l'heure réelle).
// Tout est inséré dans UNE transaction : 500 INSERT séparés seraient beaucoup plus lents.
//
// # Retour
//
// Les identifiants des acheteurs créés.
func seedConcurrence(t *testing.T, db *sql.DB, stock, nbAcheteurs int) []int64 {
	t.Helper()

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("ouverture de la transaction de préparation : %v", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`INSERT INTO users (email, password_hash, role) VALUES ('vendeur@test.fr', 'hash', 'seller')`); err != nil {
		t.Fatalf("création du vendeur : %v", err)
	}

	acheteurs := make([]int64, 0, nbAcheteurs)
	for i := 0; i < nbAcheteurs; i++ {
		res, err := tx.Exec(`INSERT INTO users (email, password_hash, role) VALUES (?, 'hash', 'buyer')`,
			fmt.Sprintf("acheteur%d@test.fr", i))
		if err != nil {
			t.Fatalf("création de l'acheteur %d : %v", i, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatalf("identifiant de l'acheteur %d : %v", i, err)
		}
		acheteurs = append(acheteurs, id)
	}

	now := time.Now().UTC()
	_, err = tx.Exec(`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
		VALUES ('Sneakers', 10000, ?, ?, ?, 1)`,
		stock, now.Add(-time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339))
	if err != nil {
		t.Fatalf("création du drop : %v", err)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("validation de la préparation : %v", err)
	}
	return acheteurs
}

// ruee lance UNE réservation par acheteur de la liste, toutes en même temps
// (une goroutine chacune), puis attend la fin et compte les réponses.
//
// # Paramètres
//
//   - t         : le test en cours
//   - reserver  : la fonction à tester (le service, ou le repository seul)
//   - acheteurs : un identifiant par tentative (le même plusieurs fois = un acheteur impatient)
func ruee(t *testing.T, reserver func(acheteurID int64) error, acheteurs []int64) bilan {
	t.Helper()

	// atomic.Int64 : un compteur que plusieurs goroutines peuvent incrémenter en même temps
	// sans data race (un simple int++ en produirait une, que -race détecterait).
	var reussies, epuisees, dejaCommandees, autres atomic.Int64
	var premiereErreur sync.Once // pour n'afficher qu'UNE erreur inattendue, pas 499
	var wg sync.WaitGroup

	for _, acheteur := range acheteurs {
		wg.Add(1)
		go func() {
			defer wg.Done()

			err := reserver(acheteur)
			switch {
			case err == nil:
				reussies.Add(1)
			case errors.Is(err, repository.ErrSoldOut):
				epuisees.Add(1)
			case errors.Is(err, repository.ErrAlreadyOrdered):
				dejaCommandees.Add(1)
			default:
				autres.Add(1)
				premiereErreur.Do(func() {
					t.Logf("erreur inattendue (acheteur %d) : %v", acheteur, err)
				})
			}
		}()
	}
	wg.Wait()

	return bilan{reussies.Load(), epuisees.Load(), dejaCommandees.Load(), autres.Load()}
}

// compterActives compte en base les commandes qui occupent une paire du drop 1.
func compterActives(t *testing.T, db *sql.DB) int {
	t.Helper()

	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM orders WHERE drop_id = 1
		AND status IN ('reserved', 'payment_pending', 'paid')`).Scan(&n)
	if err != nil {
		t.Fatalf("comptage des commandes actives : %v", err)
	}
	return n
}

// TestOrderService_Concurrence_500Acheteurs est le test exigé par le sujet :
// 500 goroutines commandent sur un drop de 50 paires, exactement 50 sont acceptées.
func TestOrderService_Concurrence_500Acheteurs(t *testing.T) {
	const stock, nbAcheteurs = 50, 500

	db := testutil.NewDB(t)
	acheteurs := seedConcurrence(t, db, stock, nbAcheteurs)
	service := NewOrderService(repository.NewSQLiteOrderRepository(db), nil)

	b := ruee(t, func(id int64) error {
		_, err := service.Reserve(context.Background(), 1, id)
		return err
	}, acheteurs)

	if b.reussies != stock {
		t.Errorf("%d commandes acceptées, %d attendues", b.reussies, stock)
	}
	if b.epuisees != nbAcheteurs-stock {
		t.Errorf("%d refus « épuisé », %d attendus", b.epuisees, nbAcheteurs-stock)
	}
	if b.autres != 0 {
		t.Errorf("%d erreurs inattendues", b.autres)
	}
	// Vérification indépendante, directement dans la base : jamais plus de commandes que de paires.
	if actives := compterActives(t, db); actives > stock {
		t.Errorf("SURVENTE : %d commandes actives pour %d paires", actives, stock)
	}
}

// TestOrderService_Concurrence_MemeAcheteur vérifie la règle 2 du sujet : un acheteur
// qui envoie 50 commandes simultanées sur le même drop n'en obtient qu'une.
func TestOrderService_Concurrence_MemeAcheteur(t *testing.T) {
	const tentatives = 50

	db := testutil.NewDB(t)
	// Un seul acheteur, et un stock de 50 : ce n'est donc jamais « épuisé » qui le refuse.
	acheteurs := seedConcurrence(t, db, 50, 1)
	service := NewOrderService(repository.NewSQLiteOrderRepository(db), nil)

	// La même identité répétée 50 fois : 50 requêtes du même acheteur en même temps.
	memeAcheteur := make([]int64, tentatives)
	for i := range memeAcheteur {
		memeAcheteur[i] = acheteurs[0]
	}

	b := ruee(t, func(id int64) error {
		_, err := service.Reserve(context.Background(), 1, id)
		return err
	}, memeAcheteur)

	if b.reussies != 1 || b.dejaCommandees != tentatives-1 {
		t.Errorf("bilan %+v : 1 acceptée et 49 « déjà commandé » attendues", b)
	}
}

// TestOrderRepository_Concurrence_BaseSeule retire le verrou du service (on appelle le
// repository directement) pour prouver que la BASE protège le stock à elle seule :
// c'est la deuxième moitié de la « double protection » exigée par le sujet.
// Ce test échoue tant que database.Open n'est pas réglé pour les écritures simultanées.
func TestOrderRepository_Concurrence_BaseSeule(t *testing.T) {
	const stock, nbAcheteurs = 50, 500

	db := testutil.NewDB(t)
	acheteurs := seedConcurrence(t, db, stock, nbAcheteurs)
	repo := repository.NewSQLiteOrderRepository(db)

	b := ruee(t, func(id int64) error {
		_, err := repo.Reserve(context.Background(), 1, id, time.Now())
		return err
	}, acheteurs)

	if b.reussies != stock || b.autres != 0 {
		t.Errorf("bilan %+v : %d acceptées et aucune erreur inattendue attendues", b, stock)
	}
	if actives := compterActives(t, db); actives != stock {
		t.Errorf("%d commandes actives en base, %d attendues", actives, stock)
	}
}

// TestOrderService_Cancel_Concurrent lance 20 annulations simultanées de la MÊME commande :
// la requête conditionnelle (UPDATE ... WHERE status = 'reserved') n'en laisse passer qu'une,
// les 19 autres reçoivent un conflit (409). Même technique pour le paiement et l'expiration.
func TestOrderService_Cancel_Concurrent(t *testing.T) {
	const tentatives = 20

	db := testutil.NewDB(t)
	acheteurs := seedConcurrence(t, db, 5, 1)
	service := NewOrderService(repository.NewSQLiteOrderRepository(db), nil)

	order, err := service.Reserve(context.Background(), 1, acheteurs[0])
	if err != nil {
		t.Fatalf("réservation : %v", err)
	}

	var reussies, conflits, autres atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < tentatives; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := service.Cancel(context.Background(), order.ID, acheteurs[0])
			switch {
			case err == nil:
				reussies.Add(1)
			case errors.Is(err, ErrOrderStatusConflict):
				conflits.Add(1)
			default:
				autres.Add(1)
			}
		}()
	}
	wg.Wait()

	if reussies.Load() != 1 || conflits.Load() != tentatives-1 || autres.Load() != 0 {
		t.Errorf("1 annulation et %d conflits attendus, obtenu %d / %d (autres : %d)",
			tentatives-1, reussies.Load(), conflits.Load(), autres.Load())
	}
	// La paire est rendue : plus aucune commande active.
	if actives := compterActives(t, db); actives != 0 {
		t.Errorf("0 commande active attendue après l'annulation, %d obtenue(s)", actives)
	}
}

// fileCompteur est une file de paiement qui accepte tout et compte les commandes reçues.
// atomic : Submit est appelée depuis plusieurs goroutines à la fois.
type fileCompteur struct {
	recues atomic.Int64
}

// Submit satisfait l'interface PaymentQueue.
func (f *fileCompteur) Submit(orderID int64) bool {
	f.recues.Add(1)
	return true
}

// TestOrderService_PayEtCancel_Course lance, pour chacune de 30 commandes, un paiement ET une
// annulation en même temps : la requête conditionnelle (UPDATE ... WHERE status = 'reserved')
// n'en laisse gagner qu'un. Jamais deux, jamais zéro, et la file ne reçoit que les paiements gagnants.
func TestOrderService_PayEtCancel_Course(t *testing.T) {
	const commandes = 30

	db := testutil.NewDB(t)
	acheteurs := seedConcurrence(t, db, commandes, commandes)
	file := &fileCompteur{}
	service := NewOrderService(repository.NewSQLiteOrderRepository(db), file)

	ids := make([]int64, commandes)
	for i, acheteur := range acheteurs {
		order, err := service.Reserve(context.Background(), 1, acheteur)
		if err != nil {
			t.Fatalf("réservation %d : %v", i, err)
		}
		ids[i] = order.ID
	}

	var paiements, annulations, conflits, autres atomic.Int64
	var wg sync.WaitGroup
	for i, id := range ids {
		acheteur := acheteurs[i]
		wg.Add(2)
		go func() { // le paiement
			defer wg.Done()
			_, err := service.Pay(context.Background(), id, acheteur)
			switch {
			case err == nil:
				paiements.Add(1)
			case errors.Is(err, ErrOrderStatusConflict):
				conflits.Add(1)
			default:
				autres.Add(1)
			}
		}()
		go func() { // l'annulation, en même temps
			defer wg.Done()
			_, err := service.Cancel(context.Background(), id, acheteur)
			switch {
			case err == nil:
				annulations.Add(1)
			case errors.Is(err, ErrOrderStatusConflict):
				conflits.Add(1)
			default:
				autres.Add(1)
			}
		}()
	}
	wg.Wait()

	// 30 commandes, 60 demandes : exactement 30 gagnantes et 30 conflits.
	if paiements.Load()+annulations.Load() != commandes || conflits.Load() != commandes || autres.Load() != 0 {
		t.Errorf("%d gagnantes et %d conflits attendus, obtenu %d paiements + %d annulations / %d conflits (autres : %d)",
			commandes, commandes, paiements.Load(), annulations.Load(), conflits.Load(), autres.Load())
	}
	// La file ne contient que les paiements qui ont gagné.
	if file.recues.Load() != paiements.Load() {
		t.Errorf("%d commande(s) en file attendue(s), %d obtenue(s)", paiements.Load(), file.recues.Load())
	}
	// Les commandes payées (payment_pending) restent actives ; les annulées ont rendu leur paire.
	if actives := compterActives(t, db); int64(actives) != paiements.Load() {
		t.Errorf("%d commande(s) active(s) attendue(s), %d obtenue(s)", paiements.Load(), actives)
	}
}
