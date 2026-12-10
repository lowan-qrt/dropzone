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
	dropService := service.NewDropService(dropRepo)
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
	// Provisoire : l'étape B7 appellera paymentPool.Stop() à l'arrêt du serveur.
	paymentPool := worker.NewPaymentPool(cfg.PaymentWorkers, orderRepo)
	paymentPool.Start(context.Background())

	orderService := service.NewOrderService(orderRepo, paymentPool)
	orderHandler := handler.NewOrderHandler(orderService)

	// Goroutine de fond : expire les réservations non payées (délai : RESERVATION_TTL).
	expirer := worker.NewExpirer(orderRepo, cfg.ReservationTTL, time.Second)
	go expirer.Run(context.Background())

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
	mux.HandleFunc("POST /orders/{id}/cancel", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Cancel)))
	mux.HandleFunc("POST /orders/{id}/pay", requireAuth(handler.RequireRole(model.RoleBuyer, orderHandler.Pay)))
	// Statistiques d'un drop : réservées au vendeur (le service vérifie que c'est SON drop).
	mux.HandleFunc("GET /drops/{id}/stats", requireAuth(handler.RequireRole(model.RoleSeller, orderHandler.DropStats)))

	log.Println("Listening on http://localhost:" + cfg.Port)
	// ListenAndServe bloque tant que le serveur tourne : il ne rend la main qu'en cas d'erreur.
	// log.Fatal affiche cette erreur puis arrête le programme.
	// "127.0.0.1" : n'accepte que les connexions de cette machine.
	log.Fatal(http.ListenAndServe("127.0.0.1:"+cfg.Port, mux))
}
