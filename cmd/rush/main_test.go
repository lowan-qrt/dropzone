// main_test.go (rush) : tests du simulateur. Il tourne contre la VRAIE API (démarrée dans le
// processus de test avec httptest), puis contre une fausse API qui survend, pour prouver qu'il
// détecte bien une survente.

package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dropzone/internal/handler"
	"dropzone/internal/model"
	"dropzone/internal/repository"
	"dropzone/internal/service"
	"dropzone/internal/testutil"
	"dropzone/internal/worker"
)

// lancerAPI démarre la vraie API (mêmes couches et mêmes routes que cmd/api) sur un port
// aléatoire, avec une base temporaire et un drop du vendeur par défaut du simulateur.
//
// # Paramètres
//
//   - t     : le test en cours (la fermeture de tout est enregistrée avec t.Cleanup)
//   - stock : le nombre de paires du drop
//
// # Retour
//
// L'adresse de l'API et la base (pour contrôler le résultat).
func lancerAPI(t *testing.T, stock int) (string, *sql.DB) {
	t.Helper()
	const secret = "secret-de-test"

	db := testutil.NewDB(t)
	userRepo := repository.NewSQLiteUserRepository(db)
	orderRepo := repository.NewSQLiteOrderRepository(db)

	pool := worker.NewPaymentPool(4, orderRepo)
	pool.Start(context.Background())
	t.Cleanup(pool.Stop) // exécuté avant la fermeture de la base (ordre inverse d'enregistrement)

	authHandler := handler.NewAuthHandler(service.NewAuthService(userRepo, secret))
	orderHandler := handler.NewOrderHandler(service.NewOrderService(orderRepo, pool))
	requireAuth := handler.RequireAuth(secret)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/register", authHandler.Register)
	mux.HandleFunc("POST /auth/login", authHandler.Login)
	mux.HandleFunc("POST /drops/{id}/orders", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Create)))
	mux.HandleFunc("POST /orders/{id}/pay", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Pay)))
	mux.HandleFunc("GET /drops/{id}/stats", requireAuth(handler.RequireRole(model.RoleSeller, orderHandler.DropStats)))

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// Le vendeur du simulateur crée son compte (il sera l'utilisateur n°1), puis le drop lui appartient.
	c := newClient(srv.URL, 4)
	if _, err := c.ouvrirSession(context.Background(), "vendeur-rush@rush.test", "seller", motDePasse); err != nil {
		t.Fatalf("création du vendeur : %v", err)
	}
	_, err := db.Exec(`INSERT INTO drops (product, price, stock, opens_at, closes_at, seller_id)
		VALUES ('Sneakers', 10000, ?, '2020-01-01T00:00:00Z', '2099-01-01T00:00:00Z', 1)`, stock)
	if err != nil {
		t.Fatalf("création du drop : %v", err)
	}
	return srv.URL, db
}

// options construit une configuration de test.
func options(t *testing.T, url string, args ...string) config {
	t.Helper()
	base := []string{"-url", url, "-drop", "1", "-wait", "20s"}
	cfg, err := lireOptions(append(base, args...), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("options : %v", err)
	}
	return cfg
}

// compterCommandes renvoie le nombre de commandes de la base ayant ce statut.
func compterCommandes(t *testing.T, db *sql.DB, statut string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM orders WHERE status = ?`, statut).Scan(&n); err != nil {
		t.Fatalf("comptage des commandes %q : %v", statut, err)
	}
	return n
}

// TestRush_Ruee lance 30 acheteurs sur un drop de 10 paires : exactement 10 réservations,
// aucune survente, tous les paiements terminés.
func TestRush_Ruee(t *testing.T) {
	url, db := lancerAPI(t, 10)
	var sortie bytes.Buffer

	err := run(context.Background(), options(t, url, "-buyers", "30", "-workers", "10"), &sortie)
	if err != nil {
		t.Fatalf("run a échoué : %v\n%s", err, sortie.String())
	}

	// 10 réponses 201 et 20 réponses 409 : jamais plus de commandes que de paires.
	for _, attendu := range []string{"30 acheteurs créés", "201 Created : 10", "409 Conflict : 20", "autres : 0",
		"Paiements lancés : 10", "Invariant respecté"} {
		if !strings.Contains(sortie.String(), attendu) {
			t.Errorf("la sortie devrait contenir %q :\n%s", attendu, sortie.String())
		}
	}

	// Contrôle indépendant, directement en base : 10 commandes au total, aucune bloquée en paiement,
	// et jamais plus de payées que de paires.
	var total int
	if err := db.QueryRow(`SELECT COUNT(*) FROM orders`).Scan(&total); err != nil || total != 10 {
		t.Errorf("10 commandes en base attendues, %d obtenue(s) (erreur : %v)", total, err)
	}
	if n := compterCommandes(t, db, "payment_pending"); n != 0 {
		t.Errorf("aucune commande ne doit rester en paiement, %d trouvée(s)", n)
	}
	if payees, refusees := compterCommandes(t, db, "paid"), compterCommandes(t, db, "payment_failed"); payees+refusees != 10 {
		t.Errorf("10 paiements traités attendus, %d payées + %d refusées", payees, refusees)
	}
}

// TestRush_MemeAcheteur vérifie la règle 2 : 50 commandes simultanées du même acheteur,
// une seule est créée.
func TestRush_MemeAcheteur(t *testing.T) {
	url, db := lancerAPI(t, 10)
	var sortie bytes.Buffer

	err := run(context.Background(), options(t, url, "-scenario", "same-buyer", "-attempts", "50"), &sortie)
	if err != nil {
		t.Fatalf("run a échoué : %v\n%s", err, sortie.String())
	}

	for _, attendu := range []string{"201 Created : 1", "409 Conflict : 49", "Règle 2 respectée"} {
		if !strings.Contains(sortie.String(), attendu) {
			t.Errorf("la sortie devrait contenir %q :\n%s", attendu, sortie.String())
		}
	}
	if n := compterCommandes(t, db, "reserved"); n != 1 {
		t.Errorf("1 seule commande en base attendue, %d trouvée(s)", n)
	}
}

// fausseAPISurvendeuse répond comme une API qui a VENDU PLUS DE PAIRES QUE LE STOCK : elle
// sert à prouver que le simulateur détecte la survente (et donc sortira avec le code 1).
func fausseAPISurvendeuse(t *testing.T, statsJSON string) string {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/register", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"token":"jeton"}`)
	})
	mux.HandleFunc("POST /drops/1/orders", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	mux.HandleFunc("GET /drops/1/stats", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, statsJSON)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestRush_DetecteUneSurvente : si les statistiques montrent plus de paires occupées que de
// stock, ou un nombre de paires restantes négatif, run renvoie errSurvente.
func TestRush_DetecteUneSurvente(t *testing.T) {
	cas := []struct {
		nom   string
		stats string
	}{
		{"trop de paires payées", `{"stock":1,"reserved":0,"payment_pending":0,"paid":2,"remaining":-1,"revenue":0}`},
		{"restantes négatives", `{"stock":5,"reserved":0,"payment_pending":0,"paid":0,"remaining":-3,"revenue":0}`},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			url := fausseAPISurvendeuse(t, c.stats)
			var sortie bytes.Buffer

			err := run(context.Background(), options(t, url, "-buyers", "3", "-workers", "2"), &sortie)

			if !errors.Is(err, errSurvente) {
				t.Fatalf("errSurvente attendue, obtenu : %v\n%s", err, sortie.String())
			}
		})
	}
}

// TestRush_ErreurTechnique : un serveur injoignable donne une erreur technique (code 2),
// jamais une fausse alerte de survente (code 1).
func TestRush_ErreurTechnique(t *testing.T) {
	srv := httptest.NewServer(http.NewServeMux())
	url := srv.URL
	srv.Close() // plus personne n'écoute à cette adresse

	err := run(context.Background(), options(t, url), &bytes.Buffer{})

	if err == nil || errors.Is(err, errSurvente) {
		t.Errorf("une erreur technique (pas une survente) était attendue, obtenu : %v", err)
	}
}

// TestVerifierInvariant vérifie la règle 1 : réservées + en paiement + payées <= stock.
func TestVerifierInvariant(t *testing.T) {
	cas := []struct {
		nom      string
		s        stats
		survente bool
	}{
		{"stock exactement vendu", stats{Stock: 10, Reserved: 3, PaymentPending: 2, Paid: 5, Remaining: 0}, false},
		{"stock non épuisé", stats{Stock: 10, Paid: 4, Remaining: 6}, false},
		{"une paire de trop", stats{Stock: 10, Reserved: 5, Paid: 6, Remaining: -1}, true},
		{"restantes négatives seules", stats{Stock: 10, Remaining: -2}, true},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			err := verifierInvariant(c.s)
			if c.survente != errors.Is(err, errSurvente) {
				t.Errorf("survente attendue : %v, erreur obtenue : %v", c.survente, err)
			}
		})
	}
}

// TestLireOptions vérifie les valeurs par défaut et le refus des options invalides.
func TestLireOptions(t *testing.T) {
	// Les valeurs par défaut sont celles de l'exemple du sujet.
	cfg, err := lireOptions([]string{"-drop", "3"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("options valides refusées : %v", err)
	}
	if cfg.dropID != 3 || cfg.buyers != 1000 || cfg.workers != 200 || cfg.scenario != "rush" || cfg.url != "http://localhost:8080" {
		t.Errorf("valeurs par défaut inattendues : %+v", cfg)
	}

	refus := [][]string{
		{},                                     // -drop obligatoire
		{"-drop", "0"},                         // drop invalide
		{"-drop", "1", "-buyers", "0"},         // au moins un acheteur
		{"-drop", "1", "-workers", "0"},        // au moins un worker
		{"-drop", "1", "-scenario", "inconnu"}, // scénario inconnu
		{"-drop", "1", "-scenario", "same-buyer", "-attempts", "1"}, // au moins 2 tentatives
	}
	for _, args := range refus {
		if _, err := lireOptions(args, &bytes.Buffer{}); err == nil {
			t.Errorf("les options %v auraient dû être refusées", args)
		}
	}

	// -h demande l'aide : ce n'est pas une erreur technique.
	if _, err := lireOptions([]string{"-h"}, &bytes.Buffer{}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("flag.ErrHelp attendue pour -h, obtenu : %v", err)
	}
}
