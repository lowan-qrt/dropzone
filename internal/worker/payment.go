// payment.go (worker) : pool de workers qui traitent les paiements en arrière-plan (règle 5 du sujet).

package worker

import (
	"context"
	"log"
	"math/rand/v2"
	"sync"
	"time"

	"dropzone/internal/model"
)

// ---------------------------------------------------------------------------
// 0. CE DONT LE POOL A BESOIN : le contrat, déclaré côté consommateur (comme OrderExpirer).
//    Le repository SQLite le satisfait sans le savoir ; les tests y branchent un faux.
// ---------------------------------------------------------------------------

// OrderPayer : les deux écritures dont un worker a besoin pour conclure un paiement.
type OrderPayer interface {
	// MarkPaid passe la commande de payment_pending à paid et enregistre la date de paiement.
	// Renvoie false si la commande n'était plus à payment_pending.
	MarkPaid(ctx context.Context, id int64, paidAt time.Time) (bool, error)

	// UpdateStatus passe la commande de « from » à « to », seulement si elle est encore à « from ».
	UpdateStatus(ctx context.Context, id int64, from, to model.OrderStatus) (bool, error)
}

// ---------------------------------------------------------------------------
// 1. LE POOL : un channel (la file d'attente) et N workers (goroutines) qui la vident.
// ---------------------------------------------------------------------------

// jobsBuffer : taille du tampon du channel, c'est-à-dire le nombre de paiements qui peuvent
// attendre qu'un worker se libère. Avec un channel SANS tampon, chaque Submit bloquerait
// jusqu'à ce qu'un worker soit disponible : la réponse 202 ne serait plus immédiate.
// Si le tampon est plein, Submit refuse (il ne bloque jamais) et l'API répond 503.
const jobsBuffer = 100

// PaymentPool traite les paiements : N goroutines lisent un même channel d'identifiants
// de commandes et simulent chacune un paiement (délai aléatoire, environ 10 % de refus).
type PaymentPool struct {
	workers int            // nombre de workers (PAYMENT_WORKERS)
	repo    OrderPayer     // l'INTERFACE, pas l'implémentation SQLite
	jobs    chan int64     // la file d'attente : les identifiants des commandes à payer
	wg      sync.WaitGroup // compte les workers vivants, pour que Stop sache quand ils ont fini

	mu     sync.Mutex // protège closed : Submit et Stop ne doivent jamais se croiser
	closed bool       // vrai une fois Stop appelé (envoyer sur un channel fermé fait paniquer)

	// Les deux comportements simulés sont des champs, pour que les tests les remplacent
	// par des valeurs fixes (sans attente ni hasard).
	pause  func() time.Duration // durée du paiement simulé
	refuse func() bool          // vrai = paiement refusé
}

// NewPaymentPool crée le pool (sans démarrer les workers : voir Start).
//
// # Paramètres
//
//   - workers : nombre de workers qui traiteront les paiements en parallèle
//   - repo    : l'accès aux commandes (le vrai repository, ou un faux dans les tests)
func NewPaymentPool(workers int, repo OrderPayer) *PaymentPool {
	return &PaymentPool{
		workers: workers,
		repo:    repo,
		jobs:    make(chan int64, jobsBuffer), // un channel AVEC tampon : la taille est la constante jobsBuffer
		// Délai aléatoire entre 50 ms et 250 ms. rand.IntN(n) tire un entier de 0 à n-1 ;
		// le tirage est sûr à appeler depuis plusieurs goroutines en même temps.
		pause:  func() time.Duration { return time.Duration(50+rand.IntN(200)) * time.Millisecond },
		refuse: func() bool { return rand.IntN(10) == 0 }, // 1 chance sur 10 : environ 10 % de refus
	}
}

// Start lance les workers. Elle rend la main tout de suite : les workers tournent en arrière-plan.
//
// # Paramètres
//
//   - ctx : contexte utilisé pour les écritures en base. Ne lui donnez PAS le contexte annulé
//     par Ctrl+C : pendant l'arrêt propre, les paiements en cours doivent pouvoir écrire
//     leur résultat. C'est Stop (et non l'annulation d'un contexte) qui arrête les workers.
func (p *PaymentPool) Start(ctx context.Context) {
	for i := 0; i < p.workers; i++ {
		// Un worker de plus à attendre : on l'ajoute au compte AVANT de lancer sa goroutine.
		p.wg.Add(1)
		// Le worker tourne dans sa propre goroutine : « go » devant l'appel de p.work(ctx).
		go p.work(ctx)
	}
}

// work est la boucle d'un worker : il prend les commandes dans le channel, une par une,
// jusqu'à ce que le channel soit fermé ET vide.
func (p *PaymentPool) work(ctx context.Context) {
	defer p.wg.Done() // à la sortie du worker (quoi qu'il arrive), on le retire du compte

	// « for ... range » sur un channel : reçoit chaque valeur, attend s'il est vide,
	// et s'arrête seulement quand le channel est fermé et entièrement vidé.
	for id := range p.jobs {
		p.pay(ctx, id)
	}
}

// pay simule le paiement d'une commande, puis enregistre le résultat en base.
//
// # Paramètres
//
//   - ctx : contexte des écritures en base
//   - id  : identifiant de la commande à payer (elle est à payment_pending)
func (p *PaymentPool) pay(ctx context.Context, id int64) {
	// Le paiement « dure » : on attend un délai simulé (time.Sleep met la goroutine en pause).
	time.Sleep(p.pause())

	if p.refuse() { // paiement refusé : la paire retourne au stock (payment_failed n'est pas un statut actif)
		modifiee, err := p.repo.UpdateStatus(ctx, id, model.StatusPaymentPending, model.StatusPaymentFailed)
		p.journaliser(id, modifiee, err)
		return
	}

	// Paiement accepté : paid, avec la date du paiement.
	modifiee, err := p.repo.MarkPaid(ctx, id, time.Now())
	p.journaliser(id, modifiee, err)
}

// journaliser signale dans le journal un résultat anormal : erreur de base, ou commande
// qui n'était plus à payment_pending (personne d'autre ne devrait la modifier).
func (p *PaymentPool) journaliser(id int64, modifiee bool, err error) {
	if err != nil {
		log.Printf("paiement : commande %d : %v", id, err)
		return
	}
	if !modifiee {
		log.Printf("paiement : commande %d : statut inattendu, résultat ignoré", id)
	}
}

// Submit met une commande dans la file d'attente des paiements. Elle ne bloque jamais.
//
// # Paramètres
//
//   - orderID : identifiant de la commande à payer (déjà passée à payment_pending)
//
// # Retour
//
// true si la commande est en file ; false si la file est pleine ou si le pool est arrêté.
func (p *PaymentPool) Submit(orderID int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return false
	}

	// select avec « default » : tente l'envoi, et si le channel est plein, passe au default
	// au lieu d'attendre. C'est ce qui rend l'envoi non bloquant.
	select {
	case p.jobs <- orderID: // envoie l'identifiant de la commande dans le channel
		return true
	default:
		return false
	}
}

// Stop arrête le pool proprement : plus aucun paiement n'est accepté, les workers terminent
// ceux déjà en file, puis Stop rend la main. C'est la réponse à la question de la soutenance :
// « que devient un paiement en cours si on arrête le serveur ? » : il va à son terme.
// Appeler Stop plusieurs fois est sans danger.
func (p *PaymentPool) Stop() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	log.Println("paiements : arrêt demandé, les paiements en cours vont se terminer")
	close(p.jobs) // ferme le channel : les workers sortent de leur boucle après l'avoir vidé
	p.mu.Unlock()

	p.wg.Wait() // attend que TOUS les workers aient fini (chacun a appelé Done)
	log.Println("paiements : tous les workers sont arrêtés")
}
