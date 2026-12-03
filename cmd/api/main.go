package main

import (
	"dropzone/internal/config"
	"dropzone/internal/database"
	"encoding/json"
	"log"
	"net/http"
)

// Créer une fonction writeJSON pour factoriser l'écriture des réponses JSON
// - status HTTP + valeur à encoder en JSON + en-têtes HTTP nécessaires
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Dropzone-Version", "1.0")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func getDrops(w http.ResponseWriter, r *http.Request) {
	drops := []string{}
	writeJSON(w, http.StatusOK, drops)
}

type APIError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, APIError{
		Error:   http.StatusText(status),
		Message: message,
	})
}

func getDropById(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "The requested drop was not found")
}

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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /drops", getDrops)
	mux.HandleFunc("GET /drops/{id}", getDropById)
	mux.HandleFunc("GET /health", getHealth)
	log.Println("Listening on http://localhost:" + cfg.Port)
	log.Fatal(http.ListenAndServe("127.0.0.1:"+cfg.Port, mux))
}

func getHealth(w http.ResponseWriter, r *http.Request) {
	response := map[string]string{"status": "ok"}
	writeJSON(w, http.StatusOK, response)
}
