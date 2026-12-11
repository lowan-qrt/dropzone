// main.go : point d'entrée de l'API (assemblage des couches, routes, démarrage du serveur).

package main

import (
	"context"
	"dropzone/internal/config"
	"dropzone/internal/database"
	"dropzone/internal/handler"
	"dropzone/internal/model"
	"dropzone/internal/repository"
	"dropzone/internal/service"
	"dropzone/internal/worker"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// main est le point d'entrée : il assemble les couches puis démarre le serveur HTTP.
// Ordre : configuration → base de données → repository → service → handler → routes.
func main() {
	// Charge la configuration depuis les variables d'environnement
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	// Ouvre la base SQLite et crée les tables
	db, err := database.Open(cfg.DatabasePath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close() // ferme la base à la sortie de main

	// Assemblage des couches, du bas vers le haut
	dropRepo := repository.NewSQLiteDropRepository(db)

	// Le repository des commandes sert à compter les commandes actives (stock restant).
	// Instance dédiée : il ne garde que db, en créer deux est sans risque.
	dropService := service.NewDropService(dropRepo, repository.NewSQLiteOrderRepository(db))
	dropHandler := handler.NewDropHandler(dropService)

	// --- Authentification et drops : assemblage ---
	userRepo := repository.NewSQLiteUserRepository(db)
	authService := service.NewAuthService(userRepo, cfg.JWTSecret)
	authHandler := handler.NewAuthHandler(authService)

	// --- Commandes : assemblage ---
	// Une seule instance du service pour tout le programme : son verrou (sync.Mutex)
	// ne protège le stock que si toutes les requêtes passent par le même.
	orderRepo := repository.NewSQLiteOrderRepository(db)

	// Pool de workers de paiement : cfg.PaymentWorkers goroutines lisent la file des paiements.
	// context.Background() volontairement : Start ne reçoit JAMAIS le contexte annulé par Ctrl+C,
	// pour que les paiements en cours puissent écrire leur résultat pendant l'arrêt propre.
	// C'est paymentPool.Stop(), appelé plus bas à l'arrêt du serveur, qui les termine.
	paymentPool := worker.NewPaymentPool(cfg.PaymentWorkers, orderRepo)
	paymentPool.Start(context.Background())

	orderService := service.NewOrderService(orderRepo, paymentPool)
	orderHandler := handler.NewOrderHandler(orderService)

	// --- Arrêt propre (B7) : le contexte annulé par Ctrl+C ---
	// signal.NotifyContext renvoie un contexte qui est ANNULÉ quand le programme reçoit un
	// signal : Ctrl+C (os.Interrupt) ou SIGTERM (la demande d'arrêt envoyée par « kill » ou par
	// un orchestrateur). stop() arrête l'écoute des signaux ; defer garantit qu'il est appelé.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Goroutine de fond : expire les réservations non payées (délai : RESERVATION_TTL).
	// Elle s'arrête quand ctx est annulé. expirerFini est fermé à sa sortie : main pourra
	// l'attendre avant de quitter (lire dans un channel fermé ne bloque pas).
	expirer := worker.NewExpirer(orderRepo, cfg.ReservationTTL, time.Second)
	expirerFini := make(chan struct{})
	go func() {
		defer close(expirerFini)
		expirer.Run(ctx)
	}()

	// Routeur : associe « MÉTHODE /chemin » à la fonction qui traite la requête.
	// {id} est un segment variable, lisible plus tard avec r.PathValue("id").
	mux := http.NewServeMux()
	mux.HandleFunc("GET /drops", dropHandler.List)
	mux.HandleFunc("GET /drops/{id}", dropHandler.GetByID)
	mux.HandleFunc("GET /health", handler.Health)

	// --- Authentification et drops : routes ---
	// Routes publiques : pas de jeton pour s'inscrire ou se connecter.
	mux.HandleFunc("POST /auth/register", authHandler.Register)
	mux.HandleFunc("POST /auth/login", authHandler.Login)

	// --- Commandes : routes ---
	// Les middlewares s'empilent comme des couches d'oignon : la requête traverse d'abord
	// requireAuth (jeton valide, identité rangée dans le contexte), puis RequireRole
	// (rôle acheteur), et seulement ensuite le handler.
	requireAuth := handler.RequireAuth(cfg.JWTSecret)
	mux.HandleFunc("POST /drops/{id}/orders", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Create)))
	mux.HandleFunc("GET /orders/{id}", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Get)))
	mux.HandleFunc("POST /orders/{id}/cancel", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Cancel)))
	mux.HandleFunc("POST /orders/{id}/pay", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Pay)))
	// Statistiques d'un drop : réservées au vendeur (le service vérifie que c'est SON drop).
	mux.HandleFunc("GET /drops/{id}/stats", requireAuth(handler.RequireRole(model.RoleSeller, orderHandler.DropStats)))

	// --- Démarrage du serveur et arrêt propre ---
	srv := &http.Server{
		Addr:    "127.0.0.1:" + cfg.Port, // "127.0.0.1" : n'accepte que les connexions de cette machine
		Handler: mux,
	}

	// ListenAndServe BLOQUE : on le lance dans une goroutine pour que main puisse, de son côté,
	// attendre le signal d'arrêt. Son erreur passe par un channel de taille 1 : la goroutine
	// peut y écrire sans attendre, même si main n'écoute plus.
	erreurServeur := make(chan error, 1)
	go func() {
		log.Println("Listening on http://localhost:" + cfg.Port)
		erreurServeur <- srv.ListenAndServe()
	}()

	// main attend le PREMIER des deux événements : Ctrl+C, ou une erreur du serveur
	// (port déjà pris, par exemple). echec reste nil dans le premier cas.
	var echec error
	select {
	case <-ctx.Done(): // le contexte est annulé : Ctrl+C ou SIGTERM
		log.Println("arrêt demandé : le serveur n'accepte plus de requêtes, les paiements en cours se terminent")
	case echec = <-erreurServeur:
		log.Printf("le serveur s'est arrêté de lui-même : %v", echec)
	}
	// Dans les deux cas : on annule ctx pour que l'expirer s'arrête aussi. Comme stop() rend
	// aux signaux leur comportement habituel, un 2e Ctrl+C coupe tout de suite si l'arrêt traîne.
	stop()

	// L'ORDRE COMPTE (guide, B7) :
	//  1. Le serveur d'abord : plus aucune nouvelle requête, et celles en cours se terminent
	//     (elles peuvent encore mettre un paiement dans la file). Sans délai maximum, une requête
	//     bloquée empêcherait de s'arrêter : on en donne 10 secondes.
	arretCtx, annuler := context.WithTimeout(context.Background(), 10*time.Second)
	defer annuler()
	if err := srv.Shutdown(arretCtx); err != nil {
		log.Printf("arrêt du serveur : %v", err)
	}

	//  2. Ensuite les workers : plus personne n'ajoute de paiement, ils terminent ceux en file.
	//     Stop() ne rend la main que quand c'est fini. Dans l'ordre inverse, les requêtes encore
	//     en cours verraient leur paiement refusé (503).
	paymentPool.Stop()

	//  3. Puis l'expirer, qui s'arrête de lui-même car ctx est annulé : on attend sa sortie.
	<-expirerFini

	//  4. La base se ferme en tout dernier : le defer db.Close() du début de main s'exécute
	//     à la sortie de main, donc après tout ce qui précède.
	log.Println("arrêt terminé")

	if echec != nil {
		// os.Exit n'exécute AUCUN defer : on ferme la base nous-mêmes avant de quitter.
		db.Close()
		os.Exit(1) // code de sortie 1 : le programme a échoué (ex. port déjà utilisé)
	}
}
