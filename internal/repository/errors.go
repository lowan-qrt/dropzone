// errors.go (repository) : erreurs communes à tous les repositories (contrat, partie 9.2).

package repository

import "errors"

// ErrNotFound : aucune ligne ne correspond à la recherche.
// Chaque service la traduit selon son contexte (404 en général, 401 au login).
var ErrNotFound = errors.New("ressource introuvable")
