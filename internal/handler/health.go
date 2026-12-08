// health.go : route GET /health, pour vérifier que l'API répond.

package handler

import "net/http"

// Health répond à GET /health : l'API est vivante.
//
// # Paramètres (imposés par net/http pour tout handler)
//
//   - w : la réponse HTTP à remplir
//   - r : la requête reçue (non utilisée ici)
//
// # Réponses
//
//   - 200 : {"status":"ok"} (ne touche pas à la base)
func Health(w http.ResponseWriter, r *http.Request) {
	response := map[string]string{"status": "ok"}
	writeJSON(w, http.StatusOK, response)
}
