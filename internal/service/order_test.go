// order_test.go (service) : tests du service des commandes (transmission, erreurs, verrou).

package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dropzone/internal/model"
	"dropzone/internal/repository"
)

// fakeOrderRepo est un faux repository : il renvoie ce qu'on lui a configuré
// et retient ce que le service lui a transmis.
type fakeOrderRepo struct {
	order   model.Order // ce que Reserve doit renvoyer
	err     error       // l'erreur que Reserve doit renvoyer (nil = aucune)
	dropID  int64       // dernier drop reçu
	buyerID int64       // dernier acheteur reçu
	now     time.Time   // dernière heure reçue

	commande   model.Order       // ce que GetByID doit renvoyer
	lectureErr error             // l'erreur que GetByID doit renvoyer
	modifiee   bool              // ce qu'UpdateStatus doit renvoyer (true = la commande a été modifiée)
	majErr     error             // l'erreur qu'UpdateStatus doit renvoyer
	majDe      model.OrderStatus // dernier statut de départ reçu par UpdateStatus
	majVers    model.OrderStatus // dernier nouveau statut reçu par UpdateStatus
	majAppels  int               // nombre d'appels à UpdateStatus

	stats    model.DropStats // ce que StatsByDrop doit renvoyer
	statsErr error           // l'erreur que StatsByDrop doit renvoyer
}

// Reserve satisfait l'interface repository.OrderRepository.
func (f *fakeOrderRepo) Reserve(ctx context.Context, dropID, buyerID int64, now time.Time) (model.Order, error) {
	f.dropID, f.buyerID, f.now = dropID, buyerID, now
	return f.order, f.err
}

// CountActive satisfait l'interface repository.OrderRepository (inutilisée par ces tests).
func (f *fakeOrderRepo) CountActive(ctx context.Context, dropID int64) (int, error) {
	return 0, nil
}

// StatsByDrop satisfait l'interface repository.OrderRepository.
func (f *fakeOrderRepo) StatsByDrop(ctx context.Context, dropID int64) (model.DropStats, error) {
	return f.stats, f.statsErr
}

// GetByID satisfait l'interface repository.OrderRepository.
func (f *fakeOrderRepo) GetByID(ctx context.Context, id int64) (model.Order, error) {
	return f.commande, f.lectureErr
}

// UpdateStatus satisfait l'interface repository.OrderRepository.
func (f *fakeOrderRepo) UpdateStatus(ctx context.Context, id int64, from, to model.OrderStatus) (bool, error) {
	f.majAppels++
	f.majDe, f.majVers = from, to
	return f.modifiee, f.majErr
}

// TestOrderService_Reserve_Transmet vérifie que le service transmet les identifiants,
// donne l'heure actuelle et renvoie la commande du repository.
func TestOrderService_Reserve_Transmet(t *testing.T) {
	repo := &fakeOrderRepo{order: model.Order{ID: 42}}
	service := NewOrderService(repo, nil)

	avant := time.Now()
	order, err := service.Reserve(context.Background(), 7, 9)
	if err != nil {
		t.Fatalf("Reserve a renvoyé une erreur : %v", err)
	}

	if order.ID != 42 {
		t.Errorf("commande 42 attendue, commande %d obtenue", order.ID)
	}
	// Les identifiants doivent arriver tels quels au repository.
	if repo.dropID != 7 || repo.buyerID != 9 {
		t.Errorf("drop/acheteur reçus : %d / %d", repo.dropID, repo.buyerID)
	}
	// Le service doit passer l'heure actuelle : elle n'est pas antérieure au début du test.
	if repo.now.Before(avant) {
		t.Error("le service doit transmettre l'heure actuelle au repository")
	}
}

// TestOrderService_Reserve_Erreurs vérifie que chaque erreur du repository est transmise
// intacte : le handler les reconnaîtra avec errors.Is pour choisir 404 ou 409.
func TestOrderService_Reserve_Erreurs(t *testing.T) {
	erreurBase := errors.New("base indisponible")

	cas := []struct {
		nom string
		err error // l'erreur que le faux repository renvoie
	}{
		{"épuisé", repository.ErrSoldOut},
		{"déjà commandé", repository.ErrAlreadyOrdered},
		{"pas encore ouvert", repository.ErrNotOpenYet},
		{"erreur technique", erreurBase},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			service := NewOrderService(&fakeOrderRepo{err: c.err}, nil)

			_, err := service.Reserve(context.Background(), 1, 2)

			if !errors.Is(err, c.err) {
				t.Errorf("erreur attendue %v, obtenue %v", c.err, err)
			}
		})
	}
}

// fakeRepoLent est un faux repository qui détecte les appels simultanés à Reserve.
// Il sert à prouver que le verrou du service fait passer les réservations une par une.
type fakeRepoLent struct {
	enCours       atomic.Int32 // nombre d'appels à Reserve en train de s'exécuter
	chevauchement atomic.Bool  // devient true si deux appels se sont exécutés en même temps
}

// Reserve satisfait l'interface repository.OrderRepository.
// Les types atomic.* sont sûrs même quand plusieurs goroutines les modifient en même temps.
func (f *fakeRepoLent) Reserve(ctx context.Context, dropID, buyerID int64, now time.Time) (model.Order, error) {
	// Add renvoie la nouvelle valeur : plus de 1 signifie qu'un autre appel était déjà en cours.
	if f.enCours.Add(1) > 1 {
		f.chevauchement.Store(true)
	}
	time.Sleep(time.Millisecond) // laisse aux autres goroutines le temps d'arriver
	f.enCours.Add(-1)
	return model.Order{}, nil
}

// CountActive satisfait l'interface repository.OrderRepository (inutilisée par ce test).
func (f *fakeRepoLent) CountActive(ctx context.Context, dropID int64) (int, error) {
	return 0, nil
}

// StatsByDrop satisfait l'interface repository.OrderRepository (inutilisée par ce test).
func (f *fakeRepoLent) StatsByDrop(ctx context.Context, dropID int64) (model.DropStats, error) {
	return model.DropStats{}, nil
}

// GetByID satisfait l'interface repository.OrderRepository (inutilisée par ce test).
func (f *fakeRepoLent) GetByID(ctx context.Context, id int64) (model.Order, error) {
	return model.Order{}, nil
}

// UpdateStatus satisfait l'interface repository.OrderRepository (inutilisée par ce test).
func (f *fakeRepoLent) UpdateStatus(ctx context.Context, id int64, from, to model.OrderStatus) (bool, error) {
	return false, nil
}

// TestOrderService_Reserve_Verrou lance 20 réservations en même temps et vérifie
// qu'elles ne se chevauchent jamais. Sans le mutex du service, ce test échoue :
// c'est la réponse à « que se passe-t-il si on retire ce mutex ? ».
func TestOrderService_Reserve_Verrou(t *testing.T) {
	repo := &fakeRepoLent{}
	service := NewOrderService(repo, nil)

	// WaitGroup : un compteur qui permet d'attendre la fin de plusieurs goroutines.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1) // une goroutine de plus à attendre
		go func() {
			defer wg.Done() // une de moins à attendre quand cette goroutine se termine
			_, _ = service.Reserve(context.Background(), 1, 2)
		}()
	}
	wg.Wait() // attend que le compteur retombe à zéro : toutes les goroutines ont fini

	if repo.chevauchement.Load() {
		t.Error("deux réservations se sont exécutées en même temps : le mutex ne protège pas")
	}
}

// TestOrderService_Cancel vérifie, cas par cas, les règles de l'annulation :
// existence (404), propriétaire (403), statut encore « reserved » (409), succès.
func TestOrderService_Cancel(t *testing.T) {
	erreurBase := errors.New("base indisponible")
	// Une commande « reserved » de l'acheteur 9 : c'est le point de départ de la plupart des cas.
	commande := model.Order{ID: 5, DropID: 1, BuyerID: 9, Status: model.StatusReserved}

	cas := []struct {
		nom          string
		repo         *fakeOrderRepo
		acheteur     int64 // l'acheteur qui demande l'annulation
		attendu      error // l'erreur attendue (nil = succès)
		majAttendues int   // nombre d'appels attendus à UpdateStatus
	}{
		{"succès", &fakeOrderRepo{commande: commande, modifiee: true}, 9, nil, 1},
		{"commande inexistante", &fakeOrderRepo{lectureErr: repository.ErrNotFound}, 9, repository.ErrNotFound, 0},
		{"commande d'un autre acheteur", &fakeOrderRepo{commande: commande, modifiee: true}, 4, ErrNotOrderOwner, 0},
		{"plus « reserved » (payée, expirée…)", &fakeOrderRepo{commande: commande, modifiee: false}, 9, ErrOrderStatusConflict, 1},
		{"erreur technique à la lecture", &fakeOrderRepo{lectureErr: erreurBase}, 9, erreurBase, 0},
		{"erreur technique à la modification", &fakeOrderRepo{commande: commande, majErr: erreurBase}, 9, erreurBase, 1},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			service := NewOrderService(c.repo, nil)

			order, err := service.Cancel(context.Background(), 5, c.acheteur)

			if !errors.Is(err, c.attendu) {
				t.Fatalf("erreur attendue %v, obtenue %v", c.attendu, err)
			}
			// Jamais de modification pour un refus de propriété ou une commande introuvable.
			if c.repo.majAppels != c.majAttendues {
				t.Errorf("%d appel(s) à UpdateStatus attendu(s), %d obtenu(s)", c.majAttendues, c.repo.majAppels)
			}
			if c.attendu == nil {
				if order.Status != model.StatusCancelled {
					t.Errorf("statut %q attendu, %q obtenu", model.StatusCancelled, order.Status)
				}
				// L'annulation ne part que de « reserved » vers « cancelled ».
				if c.repo.majDe != model.StatusReserved || c.repo.majVers != model.StatusCancelled {
					t.Errorf("UpdateStatus appelé avec %q -> %q", c.repo.majDe, c.repo.majVers)
				}
			}
		})
	}
}

// fakeQueue est une fausse file de paiement : elle retient les commandes reçues
// et accepte ou refuse selon sa configuration.
type fakeQueue struct {
	accepte bool    // ce que Submit doit renvoyer (false = file pleine ou arrêtée)
	recus   []int64 // les commandes reçues, dans l'ordre
}

// Submit satisfait l'interface PaymentQueue.
func (f *fakeQueue) Submit(orderID int64) bool {
	f.recus = append(f.recus, orderID)
	return f.accepte
}

// TestOrderService_Pay vérifie, cas par cas, les règles du paiement :
// existence (404), propriétaire (403), statut « reserved » (409), file saturée (503), succès.
func TestOrderService_Pay(t *testing.T) {
	erreurBase := errors.New("base indisponible")
	commande := model.Order{ID: 5, DropID: 1, BuyerID: 9, Status: model.StatusReserved}

	cas := []struct {
		nom          string
		repo         *fakeOrderRepo
		fileAccepte  bool  // la file de paiement accepte-t-elle la commande ?
		acheteur     int64 // l'acheteur qui paie
		attendu      error // l'erreur attendue (nil = succès)
		majAttendues int   // nombre d'appels attendus à UpdateStatus
		enFile       int   // nombre de commandes attendues dans la file de paiement
	}{
		{"succès", &fakeOrderRepo{commande: commande, modifiee: true}, true, 9, nil, 1, 1},
		{"commande inexistante", &fakeOrderRepo{lectureErr: repository.ErrNotFound}, true, 9, repository.ErrNotFound, 0, 0},
		{"commande d'un autre acheteur", &fakeOrderRepo{commande: commande, modifiee: true}, true, 4, ErrNotOrderOwner, 0, 0},
		{"plus « reserved »", &fakeOrderRepo{commande: commande, modifiee: false}, true, 9, ErrOrderStatusConflict, 1, 0},
		{"file de paiement saturée", &fakeOrderRepo{commande: commande, modifiee: true}, false, 9, ErrPaymentBusy, 2, 1},
		{"erreur technique à la lecture", &fakeOrderRepo{lectureErr: erreurBase}, true, 9, erreurBase, 0, 0},
		{"erreur technique à la modification", &fakeOrderRepo{commande: commande, majErr: erreurBase}, true, 9, erreurBase, 1, 0},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			file := &fakeQueue{accepte: c.fileAccepte}
			service := NewOrderService(c.repo, file)

			order, err := service.Pay(context.Background(), 5, c.acheteur)

			if !errors.Is(err, c.attendu) {
				t.Fatalf("erreur attendue %v, obtenue %v", c.attendu, err)
			}
			if c.repo.majAppels != c.majAttendues {
				t.Errorf("%d appel(s) à UpdateStatus attendu(s), %d obtenu(s)", c.majAttendues, c.repo.majAppels)
			}
			if len(file.recus) != c.enFile {
				t.Errorf("%d commande(s) en file attendue(s), %d obtenue(s)", c.enFile, len(file.recus))
			}
			if c.attendu == nil {
				if order.Status != model.StatusPaymentPending {
					t.Errorf("statut %q attendu, %q obtenu", model.StatusPaymentPending, order.Status)
				}
				if c.repo.majDe != model.StatusReserved || c.repo.majVers != model.StatusPaymentPending {
					t.Errorf("UpdateStatus appelé avec %q -> %q", c.repo.majDe, c.repo.majVers)
				}
				if file.recus[0] != 5 {
					t.Errorf("la commande 5 devait être mise en file, obtenu %d", file.recus[0])
				}
			}
			// File saturée : la commande doit être REMISE à « reserved » (dernier appel : payment_pending -> reserved),
			// sinon elle resterait bloquée en paiement pour toujours.
			if errors.Is(c.attendu, ErrPaymentBusy) &&
				(c.repo.majDe != model.StatusPaymentPending || c.repo.majVers != model.StatusReserved) {
				t.Errorf("la commande devait repasser à reserved, dernier appel : %q -> %q", c.repo.majDe, c.repo.majVers)
			}
		})
	}
}

// TestOrderService_Stats vérifie les règles de GET /drops/{id}/stats : le drop existe (404),
// seul son vendeur reçoit les chiffres (403), les erreurs techniques sont transmises.
func TestOrderService_Stats(t *testing.T) {
	erreurBase := errors.New("base indisponible")
	// Un drop du vendeur 9, avec quelques ventes.
	stats := model.DropStats{SellerID: 9, Stock: 10, Reserved: 1, PaymentPending: 1, Paid: 2, Remaining: 6, Revenue: 20000}

	cas := []struct {
		nom     string
		repo    *fakeOrderRepo
		vendeur int64 // le vendeur qui demande les statistiques
		attendu error // l'erreur attendue (nil = succès)
		rendues bool  // les chiffres doivent-ils être renvoyés ?
	}{
		{"son propre drop", &fakeOrderRepo{stats: stats}, 9, nil, true},
		{"drop d'un autre vendeur", &fakeOrderRepo{stats: stats}, 4, ErrNotDropSeller, false},
		{"drop inexistant", &fakeOrderRepo{statsErr: repository.ErrDropNotFound}, 9, repository.ErrDropNotFound, false},
		{"erreur technique", &fakeOrderRepo{statsErr: erreurBase}, 9, erreurBase, false},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			service := NewOrderService(c.repo, nil)

			resultat, err := service.Stats(context.Background(), 1, c.vendeur)

			if !errors.Is(err, c.attendu) {
				t.Fatalf("erreur attendue %v, obtenue %v", c.attendu, err)
			}
			if c.rendues && resultat != stats {
				t.Errorf("statistiques %+v attendues, %+v obtenues", stats, resultat)
			}
			// Un refus ne doit jamais laisser filtrer un chiffre.
			if !c.rendues && resultat != (model.DropStats{}) {
				t.Errorf("aucune statistique ne devait être renvoyée, obtenu %+v", resultat)
			}
		})
	}
}

// TestOrderService_Get vérifie les règles de GET /orders/{id} : la commande existe (404),
// elle est à l'acheteur (403), et rien ne fuite quand elle est à un autre.
func TestOrderService_Get(t *testing.T) {
	erreurBase := errors.New("base indisponible")
	commande := model.Order{ID: 5, DropID: 1, BuyerID: 9, Status: model.StatusPaid}

	cas := []struct {
		nom      string
		repo     *fakeOrderRepo
		acheteur int64 // l'acheteur qui demande la commande
		attendu  error // l'erreur attendue (nil = succès)
	}{
		{"sa propre commande", &fakeOrderRepo{commande: commande}, 9, nil},
		{"commande inexistante", &fakeOrderRepo{lectureErr: repository.ErrNotFound}, 9, repository.ErrNotFound},
		{"commande d'un autre acheteur", &fakeOrderRepo{commande: commande}, 4, ErrNotOrderOwner},
		{"erreur technique", &fakeOrderRepo{lectureErr: erreurBase}, 9, erreurBase},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			service := NewOrderService(c.repo, nil)

			order, err := service.Get(context.Background(), 5, c.acheteur)

			if !errors.Is(err, c.attendu) {
				t.Fatalf("erreur attendue %v, obtenue %v", c.attendu, err)
			}
			if c.attendu == nil && order != commande {
				t.Errorf("commande %+v attendue, %+v obtenue", commande, order)
			}
			// Un refus ne doit jamais laisser filtrer la commande d'un autre acheteur.
			if c.attendu != nil && order != (model.Order{}) {
				t.Errorf("aucune donnée ne devait être renvoyée, obtenu %+v", order)
			}
			// Une lecture ne modifie jamais rien.
			if c.repo.majAppels != 0 {
				t.Errorf("aucun changement de statut attendu, %d appel(s) à UpdateStatus", c.repo.majAppels)
			}
		})
	}
}
