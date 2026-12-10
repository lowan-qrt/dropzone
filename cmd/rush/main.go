// main.go (rush) : simulateur de ruée. Il lance des centaines d'acheteurs contre l'API et
// vérifie qu'il n'y a JAMAIS de survente (règles 1 et 2 du sujet).
//
// Exemple : go run ./cmd/rush -url http://localhost:8080 -drop 1 -buyers 1000 -workers 200
//
// Codes de sortie : 0 = tout est correct ; 1 = SURVENTE détectée ; 2 = erreur technique
// (serveur injoignable, mauvais paramètres, drop introuvable...).

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// 0. LES OPTIONS : ce que l'utilisateur règle en ligne de commande.
// ---------------------------------------------------------------------------

// motDePasse est le mot de passe de tous les acheteurs créés par le simulateur.
const motDePasse = "rush-mot-de-passe-123"

// errSurvente signale que l'API a vendu plus de paires qu'il n'en existe : c'est un échec
// du PROJET (code de sortie 1), pas une panne du simulateur (code 2).
var errSurvente = errors.New("SURVENTE détectée")

// config regroupe les options de la ligne de commande.
type config struct {
	url            string        // adresse de l'API, par exemple http://localhost:8080
	dropID         int64         // le drop attaqué
	buyers         int           // nombre d'acheteurs à créer (scénario « rush »)
	workers        int           // nombre maximum de requêtes en même temps
	scenario       string        // « rush » ou « same-buyer »
	attempts       int           // nombre de commandes simultanées du même acheteur (scénario « same-buyer »)
	sellerEmail    string        // le vendeur du drop (nécessaire pour lire les statistiques)
	sellerPassword string        // son mot de passe
	wait           time.Duration // durée maximale d'attente de la fin des paiements
}

// lireOptions lit et valide les options.
//
// # Paramètres
//
//   - args   : les arguments de la ligne de commande, sans le nom du programme
//   - sortie : où le paquet flag écrit l'aide et ses messages d'erreur
//
// # Retour
//
// La configuration, ou une erreur (flag.ErrHelp si l'utilisateur a demandé l'aide avec -h).
func lireOptions(args []string, sortie io.Writer) (config, error) {
	var cfg config

	// Un FlagSet est un jeu d'options indépendant : ça permet de tester la lecture sans toucher
	// aux vraies options du programme. ContinueOnError : il renvoie l'erreur au lieu d'arrêter.
	fs := flag.NewFlagSet("rush", flag.ContinueOnError)
	fs.SetOutput(sortie)

	fs.StringVar(&cfg.url, "url", "http://localhost:8080", "adresse de l'API")
	fs.Int64Var(&cfg.dropID, "drop", 0, "identifiant du drop à attaquer (obligatoire)")
	fs.IntVar(&cfg.buyers, "buyers", 1000, "nombre d'acheteurs (scénario rush)")
	fs.IntVar(&cfg.workers, "workers", 200, "nombre maximum de requêtes en même temps")
	fs.StringVar(&cfg.scenario, "scenario", "rush", "rush (tous les acheteurs) ou same-buyer (un seul acheteur, commandes simultanées)")
	fs.IntVar(&cfg.attempts, "attempts", 50, "commandes simultanées du même acheteur (scénario same-buyer)")
	fs.StringVar(&cfg.sellerEmail, "seller-email", "vendeur-rush@rush.test", "e-mail du vendeur du drop (créé s'il n'existe pas)")
	fs.StringVar(&cfg.sellerPassword, "seller-password", motDePasse, "mot de passe du vendeur")
	fs.DurationVar(&cfg.wait, "wait", time.Minute, "durée maximale d'attente de la fin des paiements")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}

	switch {
	case cfg.dropID <= 0:
		return config{}, errors.New("l'option -drop est obligatoire (identifiant du drop, supérieur à 0)")
	case cfg.buyers < 1:
		return config{}, errors.New("-buyers doit valoir au moins 1")
	case cfg.workers < 1:
		return config{}, errors.New("-workers doit valoir au moins 1")
	case cfg.attempts < 2:
		return config{}, errors.New("-attempts doit valoir au moins 2")
	case cfg.scenario != "rush" && cfg.scenario != "same-buyer":
		return config{}, fmt.Errorf("-scenario inconnu %q : rush ou same-buyer", cfg.scenario)
	}
	return cfg, nil
}

// ---------------------------------------------------------------------------
// 1. LE CLIENT HTTP : un seul http.Client partagé par toutes les goroutines.
// ---------------------------------------------------------------------------

// client parle à l'API. Il contient UN http.Client, partagé par toutes les goroutines :
// c'est sûr (http.Client est fait pour ça) et nécessaire, car il réutilise les connexions
// déjà ouvertes au lieu d'en recréer une par requête.
type client struct {
	base string       // adresse de l'API, sans « / » final
	http *http.Client // le client partagé
}

// newClient crée le client partagé.
//
// # Paramètres
//
//   - base    : adresse de l'API
//   - workers : nombre maximum de connexions en même temps (le transport les plafonne)
func newClient(base string, workers int) *client {
	transport := &http.Transport{
		MaxConnsPerHost:     workers, // jamais plus de connexions simultanées que de workers
		MaxIdleConnsPerHost: workers, // garde les connexions ouvertes pour les réutiliser
		MaxIdleConns:        workers,
		IdleConnTimeout:     30 * time.Second,
	}
	return &client{
		base: strings.TrimRight(base, "/"),
		http: &http.Client{Transport: transport, Timeout: time.Minute},
	}
}

// appeler envoie une requête à l'API et renvoie le code de réponse et le corps.
//
// # Paramètres
//
//   - ctx     : contexte (Ctrl+C annule les requêtes en cours)
//   - methode : GET ou POST
//   - chemin  : par exemple "/drops/1/orders"
//   - jeton   : le jeton JWT à envoyer, ou "" pour une route publique
//   - corps   : la valeur à envoyer en JSON, ou nil
//
// # Retour
//
// Le code HTTP et le corps de la réponse ; une erreur seulement si la requête n'a pas abouti
// (serveur injoignable, délai dépassé). Un 409 ou un 500 n'est PAS une erreur ici : c'est une réponse.
func (c *client) appeler(ctx context.Context, methode, chemin, jeton string, corps any) (int, []byte, error) {
	var lecteur io.Reader
	if corps != nil {
		octets, err := json.Marshal(corps)
		if err != nil {
			return 0, nil, err
		}
		lecteur = bytes.NewReader(octets)
	}

	req, err := http.NewRequestWithContext(ctx, methode, c.base+chemin, lecteur)
	if err != nil {
		return 0, nil, err
	}
	if corps != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if jeton != "" {
		req.Header.Set("Authorization", "Bearer "+jeton)
	}

	reponse, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	// Toujours fermer ET lire le corps jusqu'au bout : sans cela, la connexion ne peut pas
	// être réutilisée par la requête suivante.
	defer reponse.Body.Close()
	octets, err := io.ReadAll(reponse.Body)
	return reponse.StatusCode, octets, err
}

// ouvrirSession inscrit un utilisateur (s'il n'existe pas déjà) puis le connecte.
//
// # Paramètres
//
//   - ctx         : contexte
//   - email, role : l'identité de l'utilisateur ; role vaut « buyer » ou « seller »
//   - mdp         : son mot de passe
//
// # Retour
//
// Le jeton JWT à envoyer dans l'en-tête Authorization, ou une erreur.
func (c *client) ouvrirSession(ctx context.Context, email, role, mdp string) (string, error) {
	identite := map[string]string{"email": email, "password": mdp, "role": role}

	// 201 : créé. 409 : e-mail déjà inscrit (le vendeur d'une exécution précédente, par
	// exemple) : ce n'est pas une erreur, on se connecte simplement.
	code, corps, err := c.appeler(ctx, http.MethodPost, "/auth/register", "", identite)
	if err != nil {
		return "", fmt.Errorf("inscription de %s : %w", email, err)
	}
	if code != http.StatusCreated && code != http.StatusConflict {
		return "", fmt.Errorf("inscription de %s : code %d : %s", email, code, corps)
	}

	code, corps, err = c.appeler(ctx, http.MethodPost, "/auth/login", "", identite)
	if err != nil {
		return "", fmt.Errorf("connexion de %s : %w", email, err)
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("connexion de %s : code %d : %s", email, code, corps)
	}

	var reponse struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(corps, &reponse); err != nil || reponse.Token == "" {
		return "", fmt.Errorf("connexion de %s : réponse sans jeton : %s", email, corps)
	}
	return reponse.Token, nil
}

// reserver envoie POST /drops/{id}/orders.
//
// # Retour
//
// Le code de réponse, l'identifiant de la commande (seulement si le code est 201), et une
// erreur si la requête n'a pas abouti.
func (c *client) reserver(ctx context.Context, jeton string, dropID int64) (int, int64, error) {
	code, corps, err := c.appeler(ctx, http.MethodPost, fmt.Sprintf("/drops/%d/orders", dropID), jeton, nil)
	if err != nil || code != http.StatusCreated {
		return code, 0, err
	}

	var commande struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(corps, &commande); err != nil {
		return code, 0, fmt.Errorf("réponse de réservation illisible : %w", err)
	}
	return code, commande.ID, nil
}

// payer envoie POST /orders/{id}/pay et renvoie le code de réponse (202 attendu).
func (c *client) payer(ctx context.Context, jeton string, commandeID int64) (int, error) {
	code, _, err := c.appeler(ctx, http.MethodPost, fmt.Sprintf("/orders/%d/pay", commandeID), jeton, nil)
	return code, err
}

// stats : les statistiques d'un drop, telles que GET /drops/{id}/stats les renvoie.
type stats struct {
	Stock          int `json:"stock"`
	Reserved       int `json:"reserved"`
	PaymentPending int `json:"payment_pending"`
	Paid           int `json:"paid"`
	Remaining      int `json:"remaining"`
	Revenue        int `json:"revenue"`
}

// occupees renvoie le nombre de paires qui ne sont plus disponibles : réservées, en cours
// de paiement ou payées.
func (s stats) occupees() int {
	return s.Reserved + s.PaymentPending + s.Paid
}

// lireStats envoie GET /drops/{id}/stats (réservé au vendeur du drop).
func (c *client) lireStats(ctx context.Context, jetonVendeur string, dropID int64) (stats, error) {
	code, corps, err := c.appeler(ctx, http.MethodGet, fmt.Sprintf("/drops/%d/stats", dropID), jetonVendeur, nil)
	if err != nil {
		return stats{}, err
	}
	if code != http.StatusOK {
		return stats{}, fmt.Errorf("statistiques du drop %d : code %d : %s", dropID, code, corps)
	}

	var s stats
	if err := json.Unmarshal(corps, &s); err != nil {
		return stats{}, fmt.Errorf("statistiques illisibles : %w", err)
	}
	return s, nil
}

// ---------------------------------------------------------------------------
// 2. LA CONCURRENCE : un pool de goroutines et un compteur partagé.
// ---------------------------------------------------------------------------

// executerEnParallele appelle fn(0), fn(1), ... fn(n-1) avec AU PLUS « workers » appels en
// même temps, et ne rend la main que quand tous sont terminés.
//
// C'est le même principe que le pool de paiement du serveur : des goroutines (les workers)
// lisent des numéros de travaux dans un channel.
//
// # Paramètres
//
//   - n       : nombre de travaux
//   - workers : nombre de goroutines qui les exécutent
//   - fn      : le travail ; il reçoit son numéro. Il est appelé depuis plusieurs goroutines à la
//     fois : il ne doit modifier une donnée partagée qu'avec un verrou, ou une case de tableau
//     qui lui est propre (fn(i) écrit seulement dans la case i).
func executerEnParallele(n, workers int, fn func(i int)) {
	travaux := make(chan int)
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1) // un worker de plus à attendre, AVANT de lancer sa goroutine
		go func() {
			defer wg.Done()
			// Lit les numéros jusqu'à ce que le channel soit fermé et vidé.
			for i := range travaux {
				fn(i)
			}
		}()
	}

	for i := 0; i < n; i++ {
		travaux <- i // bloque tant qu'aucun worker n'est libre
	}
	// Plus de travaux : on ferme le channel, les workers sortent de leur boucle.
	close(travaux)
	// On attend que tous les workers aient fini.
	wg.Wait()
}

// compteur compte les réponses par code HTTP. Il est écrit par plusieurs goroutines à la fois :
// une map écrite sans protection est une DATA RACE (écriture concurrente, le programme peut
// planter). Le mutex fait passer une goroutine à la fois.
type compteur struct {
	mu      sync.Mutex
	parCode map[int]int // code HTTP -> nombre de réponses ; la clé 0 compte les requêtes sans réponse
	erreur  error       // la première erreur réseau rencontrée, pour le message final
}

// newCompteur crée un compteur vide.
func newCompteur() *compteur {
	return &compteur{parCode: make(map[int]int)}
}

// ajouter enregistre une réponse (code) ou, si err n'est pas nil, une requête sans réponse.
func (c *compteur) ajouter(code int, err error) {
	c.mu.Lock() // prend le verrou : les autres goroutines attendent ici
	defer c.mu.Unlock()

	if err != nil {
		code = 0
		if c.erreur == nil {
			c.erreur = err
		}
	}
	c.parCode[code]++
}

// nombre renvoie le nombre de réponses ayant ce code.
func (c *compteur) nombre(code int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.parCode[code]
}

// autres renvoie le nombre de réponses dont le code n'est PAS dans la liste, avec le détail
// (« 500×3, 0×2 »).
func (c *compteur) autres(attendus ...int) (int, string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	total := 0
	var details []string
	for code, nb := range c.parCode {
		connu := false
		for _, a := range attendus {
			if a == code {
				connu = true
			}
		}
		if !connu {
			total += nb
			details = append(details, fmt.Sprintf("%d×%d", code, nb))
		}
	}
	return total, strings.Join(details, ", ")
}

// ---------------------------------------------------------------------------
// 3. LES SCÉNARIOS
// ---------------------------------------------------------------------------

// verifierInvariant contrôle la règle 1 du sujet : paires réservées + en paiement + payées
// ne dépassent jamais le stock. Un nombre de paires restantes négatif est le signe d'une survente.
//
// # Retour
//
// nil si tout est correct, sinon une erreur qui enveloppe errSurvente.
func verifierInvariant(s stats) error {
	if s.occupees() > s.Stock || s.Remaining < 0 {
		return fmt.Errorf("%w : %d paires occupées pour un stock de %d (restantes : %d)",
			errSurvente, s.occupees(), s.Stock, s.Remaining)
	}
	return nil
}

// run exécute le scénario choisi.
//
// # Retour
//
// nil si tout est correct ; une erreur enveloppant errSurvente s'il y a survente ; toute autre
// erreur est technique.
func run(ctx context.Context, cfg config, sortie io.Writer) error {
	c := newClient(cfg.url, cfg.workers)

	// Le vendeur est nécessaire pour lire les statistiques : GET /drops/{id}/stats est réservé
	// au vendeur du DROP. Il doit donc être celui qui a créé le drop attaqué.
	jetonVendeur, err := c.ouvrirSession(ctx, cfg.sellerEmail, "seller", cfg.sellerPassword)
	if err != nil {
		return fmt.Errorf("session du vendeur : %w", err)
	}
	avant, err := c.lireStats(ctx, jetonVendeur, cfg.dropID)
	if err != nil {
		return fmt.Errorf("le drop %d existe-t-il, et appartient-il à %s ? %w", cfg.dropID, cfg.sellerEmail, err)
	}
	fmt.Fprintf(sortie, "Drop %d avant la ruée : stock %d · paires occupées %d · restantes %d\n",
		cfg.dropID, avant.Stock, avant.occupees(), avant.Remaining)

	if cfg.scenario == "same-buyer" {
		return scenarioMemeAcheteur(ctx, c, cfg, jetonVendeur, sortie)
	}
	return scenarioRuee(ctx, c, cfg, jetonVendeur, avant, sortie)
}

// commande : une commande créée pendant la ruée, avec le jeton de son acheteur (pour la payer).
type commande struct {
	jeton string
	id    int64
}

// scenarioRuee crée les acheteurs, les lance tous sur le drop, puis paie les commandes obtenues
// et vérifie l'invariant (règles 1 et 5 du sujet).
func scenarioRuee(ctx context.Context, c *client, cfg config, jetonVendeur string, avant stats, sortie io.Writer) error {
	// --- 1. Les acheteurs : inscription + connexion de chacun, en parallèle. ---
	// Chaque goroutine écrit dans SA case du tableau : pas besoin de verrou.
	// Le préfixe change à chaque exécution : on peut relancer sans « e-mail déjà utilisé ».
	prefixe := fmt.Sprintf("rush%d", time.Now().UnixNano())
	jetons := make([]string, cfg.buyers)
	creation := newCompteur()
	executerEnParallele(cfg.buyers, cfg.workers, func(i int) {
		jeton, err := c.ouvrirSession(ctx, fmt.Sprintf("%s-%d@rush.test", prefixe, i), "buyer", motDePasse)
		jetons[i] = jeton // reste "" en cas d'échec
		creation.ajouter(http.StatusOK, err)
	})
	crees := creation.nombre(http.StatusOK)
	fmt.Fprintf(sortie, "%d acheteurs créés\n", crees)
	if crees == 0 {
		return fmt.Errorf("aucun acheteur créé : %w", creation.erreur)
	}

	// --- 2. La ruée : chaque acheteur tente de réserver une paire. ---
	reponses := newCompteur()
	var mu sync.Mutex
	var obtenues []commande // les commandes créées (201), à payer ensuite
	debut := time.Now()
	executerEnParallele(cfg.buyers, cfg.workers, func(i int) {
		if jetons[i] == "" {
			return // cet acheteur n'a pas pu être créé
		}
		code, id, err := c.reserver(ctx, jetons[i], cfg.dropID)
		reponses.ajouter(code, err)
		if code == http.StatusCreated {
			mu.Lock()
			obtenues = append(obtenues, commande{jeton: jetons[i], id: id})
			mu.Unlock()
		}
	})
	autres, detail := reponses.autres(http.StatusCreated, http.StatusConflict)
	fmt.Fprintf(sortie, "Ruée : %d commandes envoyées en %s\n", crees, time.Since(debut).Round(time.Millisecond))
	fmt.Fprintf(sortie, "201 Created : %d\n409 Conflict : %d\nautres : %d", reponses.nombre(http.StatusCreated), reponses.nombre(http.StatusConflict), autres)
	if detail != "" {
		fmt.Fprintf(sortie, " (%s)", detail)
	}
	fmt.Fprintln(sortie)

	// Contrôle n°1 : juste après la ruée, avant tout paiement.
	apresRuee, err := c.lireStats(ctx, jetonVendeur, cfg.dropID)
	if err != nil {
		return err
	}
	if err := verifierInvariant(apresRuee); err != nil {
		return err
	}

	// --- 3. Les paiements : chaque acheteur qui a obtenu une paire la paie. ---
	paiements := newCompteur()
	executerEnParallele(len(obtenues), cfg.workers, func(i int) {
		code, err := c.payer(ctx, obtenues[i].jeton, obtenues[i].id)
		paiements.ajouter(code, err)
	})
	lances := paiements.nombre(http.StatusAccepted)
	fmt.Fprintf(sortie, "Paiements lancés : %d\n", lances)
	if autres, detail := paiements.autres(http.StatusAccepted); autres > 0 {
		fmt.Fprintf(sortie, "paiements refusés par l'API (autres que 202) : %d (%s)\n", autres, detail)
	}

	// --- 4. Le bilan, une fois les paiements terminés (plus aucun « en paiement »). ---
	final, err := attendreFinDesPaiements(ctx, c, jetonVendeur, cfg.dropID, cfg.wait)
	if err != nil {
		return err
	}
	payees := final.Paid - avant.Paid
	refusees := lances - payees - final.PaymentPending
	fmt.Fprintf(sortie, "Bilan du drop %d : stock %d · payées %d · refusées %d · restantes %d · chiffre d'affaires %d centimes\n",
		cfg.dropID, final.Stock, payees, refusees, final.Remaining, final.Revenue)

	// Contrôle n°2 : après les paiements.
	if err := verifierInvariant(final); err != nil {
		return err
	}
	fmt.Fprintf(sortie, "Invariant respecté : %d ≤ %d ✔\n", final.occupees(), final.Stock)
	return nil
}

// attendreFinDesPaiements relit les statistiques jusqu'à ce qu'aucune commande ne soit plus
// « en paiement » (les workers du serveur ont fini), ou jusqu'à la fin du délai.
func attendreFinDesPaiements(ctx context.Context, c *client, jetonVendeur string, dropID int64, delai time.Duration) (stats, error) {
	limite := time.Now().Add(delai)
	for {
		s, err := c.lireStats(ctx, jetonVendeur, dropID)
		if err != nil {
			return stats{}, err
		}
		if s.PaymentPending == 0 {
			return s, nil
		}
		if time.Now().After(limite) {
			return s, fmt.Errorf("paiements non terminés après %s : %d encore en cours", delai, s.PaymentPending)
		}

		// Pause de 250 ms, interrompue si l'utilisateur fait Ctrl+C.
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// scenarioMemeAcheteur vérifie la règle 2 du sujet : un même acheteur qui envoie plusieurs
// commandes EN MÊME TEMPS n'en obtient qu'une seule.
func scenarioMemeAcheteur(ctx context.Context, c *client, cfg config, jetonVendeur string, sortie io.Writer) error {
	email := fmt.Sprintf("rush%d-seul@rush.test", time.Now().UnixNano())
	jeton, err := c.ouvrirSession(ctx, email, "buyer", motDePasse)
	if err != nil {
		return fmt.Errorf("création de l'acheteur : %w", err)
	}
	fmt.Fprintf(sortie, "1 acheteur créé : il va envoyer %d commandes en même temps\n", cfg.attempts)

	reponses := newCompteur()
	depart := make(chan struct{}) // le « coup de feu » : fermé pour libérer toutes les goroutines d'un coup
	var wg sync.WaitGroup
	for i := 0; i < cfg.attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-depart // toutes les goroutines attendent ici, prêtes
			code, _, err := c.reserver(ctx, jeton, cfg.dropID)
			reponses.ajouter(code, err)
		}()
	}
	close(depart) // lire dans un channel fermé ne bloque plus : tout le monde part ensemble
	wg.Wait()

	creees := reponses.nombre(http.StatusCreated)
	autres, detail := reponses.autres(http.StatusCreated, http.StatusConflict)
	fmt.Fprintf(sortie, "201 Created : %d\n409 Conflict : %d\nautres : %d", creees, reponses.nombre(http.StatusConflict), autres)
	if detail != "" {
		fmt.Fprintf(sortie, " (%s)", detail)
	}
	fmt.Fprintln(sortie)

	// Règle 2 : une seule commande active par acheteur et par drop.
	if creees > 1 {
		return fmt.Errorf("%w : le même acheteur a obtenu %d commandes sur le même drop", errSurvente, creees)
	}
	if creees == 0 {
		fmt.Fprintln(sortie, "(aucune commande créée : le drop est peut-être épuisé ou fermé)")
	}

	final, err := c.lireStats(ctx, jetonVendeur, cfg.dropID)
	if err != nil {
		return err
	}
	if err := verifierInvariant(final); err != nil {
		return err
	}
	fmt.Fprintf(sortie, "Règle 2 respectée : au plus 1 commande pour cet acheteur ✔\nInvariant respecté : %d ≤ %d ✔\n",
		final.occupees(), final.Stock)
	return nil
}

// main lit les options, lance le scénario, et choisit le code de sortie.
func main() {
	cfg, err := lireOptions(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0) // -h : l'aide a déjà été affichée
		}
		fmt.Fprintln(os.Stderr, "erreur :", err)
		os.Exit(2)
	}

	// Ctrl+C annule le contexte : les requêtes en cours s'arrêtent proprement.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	err = run(ctx, cfg, os.Stdout)
	switch {
	case errors.Is(err, errSurvente):
		fmt.Fprintln(os.Stderr, "ÉCHEC :", err)
		os.Exit(1) // code de sortie 1 : le sujet exige un échec en cas de survente
	case err != nil:
		fmt.Fprintln(os.Stderr, "erreur :", err)
		os.Exit(2)
	}
}
