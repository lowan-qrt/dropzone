// response.go : utilitaires communs pour écrire les réponses JSON et les erreurs.

package handler

import (
	"encoding/json"
	"net/http"
)

// APIError est le format unique de toutes les erreurs renvoyées par l'API.
type APIError struct {
	Error   string `json:"error"`   // libellé standard du code HTTP (ex. "Not Found")
	Message string `json:"message"` // explication lisible pour le client
}

// writeJSON écrit une réponse JSON : en-têtes, code de statut, puis le corps.
//
// # Paramètres
//
//   - w : la réponse HTTP dans laquelle on écrit
//   - status : code HTTP (ex. [http.StatusOK] = 200)
//   - v : n'importe quelle valeur (any) à encoder en JSON
//
// # Attention
//
// L'ordre compte : les en-têtes doivent être posés AVANT WriteHeader,
// et WriteHeader AVANT d'écrire le corps, sinon ils sont ignorés.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Dropzone-Version", "1.0")
	w.WriteHeader(status)
	// Encode transforme v en JSON et l'écrit directement dans w.
	// Son erreur est ignorée ici : le statut est déjà parti, on ne peut plus rien changer.
	json.NewEncoder(w).Encode(v)
}

// writeError écrit une réponse d'erreur au format [APIError].
//
// # Paramètres
//
//   - w : la réponse HTTP dans laquelle on écrit
//   - status : code HTTP de l'erreur (ex. [http.StatusNotFound] = 404)
//   - message : explication destinée au client (jamais de détail technique interne)
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, APIError{
		Error:   http.StatusText(status),
		Message: message,
	})
}
