// config.go : lecture de la configuration depuis les variables d'environnement.

package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config regroupe les réglages de l'application, lus depuis les variables d'environnement.
type Config struct {
	Port           string        // port d'écoute du serveur HTTP
	DatabasePath   string        // chemin du fichier SQLite
	JWTSecret      string        // secret de signature des jetons JWT
	PaymentWorkers int           // nombre de workers de paiement en parallèle
	ReservationTTL time.Duration // durée avant l'expiration d'une réservation non payée
}

// Load lit les variables d'environnement et renvoie la [Config] complète.
//
// # Variables lues
//
//   - PORT : port d'écoute (défaut "8080")
//   - DATABASE_PATH : fichier SQLite (défaut "dropzone.db")
//   - JWT_SECRET : secret de signature des jetons (OBLIGATOIRE, pas de défaut)
//   - PAYMENT_WORKERS : nombre de workers de paiement (entier, défaut 4)
//   - RESERVATION_TTL : durée de réservation, format Go comme "30s" ou "2m" (défaut 30s)
//
// # Retour
//
// La configuration, ou une erreur si JWT_SECRET est absent
// ou si un nombre ou une durée est invalide.
func Load() (Config, error) {
	// Port d'écoute du serveur (défaut : 8080)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Chemin du fichier SQLite (défaut : dropzone.db)
	dbPath := os.Getenv("DATABASE_PATH")
	if dbPath == "" {
		dbPath = "dropzone.db"
	}

	// Le secret JWT est obligatoire : jamais de valeur par défaut dans le dépôt
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		return Config{}, errors.New("JWT_SECRET est obligatoire")
	}

	// Nombre de workers de paiement (défaut : 4)
	workers := 4
	if v := os.Getenv("PAYMENT_WORKERS"); v != "" {
		number, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("PAYMENT_WORKERS invalide : %w", err)
		}
		// Zéro worker : la file se remplirait et aucun paiement ne serait jamais traité.
		if number < 1 {
			return Config{}, fmt.Errorf("PAYMENT_WORKERS doit valoir au moins 1, reçu %d", number)
		}
		workers = number
	}

	// Durée avant expiration d'une réservation (défaut : 30s)
	ttl := 30 * time.Second
	if v := os.Getenv("RESERVATION_TTL"); v != "" {
		duration, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("RESERVATION_TTL invalide : %w", err)
		}
		ttl = duration
	}

	return Config{
		Port:           port,
		DatabasePath:   dbPath,
		JWTSecret:      secret,
		PaymentWorkers: workers,
		ReservationTTL: ttl,
	}, nil
}
