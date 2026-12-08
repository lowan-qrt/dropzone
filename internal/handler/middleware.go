// middleware.go (handler) : vérification du jeton et du rôle avant d'appeler un handler.

package handler

import (
	"context"
	"net/http"
	"strings"

	"dropzone/internal/auth"
	"dropzone/internal/model"
)

// ctxKey : type privé pour les clés du contexte.
// Un autre package ne peut pas créer une clé de ce type, donc aucune collision possible.
type ctxKey string

// Les deux informations rangées dans le contexte de la requête.
const (
	ctxKeyUserID ctxKey = "userID"
	ctxKeyRole   ctxKey = "role"
)

// ContextWithUser renvoie un contexte qui contient l'identité de l'utilisateur.
// Utilisé par RequireAuth, et dans les tests pour simuler un utilisateur connecté.
//
// # Paramètres
//
//   - ctx    : contexte de départ (en général r.Context())
//   - userID : identifiant de l'utilisateur
//   - role   : rôle de l'utilisateur (buyer ou seller)
func ContextWithUser(ctx context.Context, userID int64, role model.Role) context.Context {
	ctx = context.WithValue(ctx, ctxKeyUserID, userID)
	return context.WithValue(ctx, ctxKeyRole, role)
}

// UserFromContext lit l'identité rangée par RequireAuth.
//
// # Retour
//
// L'identifiant, le rôle, et ok = false si aucun utilisateur n'est présent
// (route non protégée par RequireAuth).
func UserFromContext(ctx context.Context) (userID int64, role model.Role, ok bool) {
	// Assertion de type : ctx.Value renvoie un any, on vérifie que c'est bien le type attendu.
	id, okID := ctx.Value(ctxKeyUserID).(int64)
	r, okRole := ctx.Value(ctxKeyRole).(model.Role)
	return id, r, okID && okRole
}

// RequireAuth fabrique un middleware qui exige un jeton valide.
// Le secret est donné une seule fois, dans main.go.
//
// # Paramètres
//
//   - secret : JWT_SECRET (cfg.JWTSecret), pour vérifier la signature des jetons
//
// # Réponses
//
//   - 401 : en-tête Authorization absent, mal formé, ou jeton invalide/expiré
//   - sinon : le handler suivant est appelé avec l'identité dans le contexte
func RequireAuth(secret string) func(http.HandlerFunc) http.HandlerFunc {
	// 1er niveau : reçoit le secret et renvoie le middleware.
	return func(next http.HandlerFunc) http.HandlerFunc {
		// 2e niveau : reçoit le handler à protéger et renvoie un handler qui l'enveloppe.
		return func(w http.ResponseWriter, r *http.Request) {
			// 1. Lecture de "Authorization: Bearer <jeton>".
			// CutPrefix retire "Bearer " et indique s'il était bien présent.
			token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !found || token == "" {
				writeError(w, http.StatusUnauthorized, "jeton manquant ou mal formé")
				return
			}

			// 2. Vérification du jeton (signature, algorithme, expiration) par le package auth.
			userID, role, err := auth.ParseToken(secret, token)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "jeton invalide ou expiré")
				return
			}

			// 3. Jeton valide : on range l'identité et on passe la main au handler suivant.
			next(w, r.WithContext(ContextWithUser(r.Context(), userID, role)))
		}
	}
}

// RequireRole exige un rôle précis. À placer APRÈS RequireAuth, qui remplit le contexte.
//
// # Paramètres
//
//   - role : rôle exigé (model.RoleBuyer ou model.RoleSeller)
//   - next : le handler à protéger
//
// # Réponses
//
//   - 401 : aucun utilisateur dans le contexte (RequireAuth oublié)
//   - 403 : utilisateur connecté, mais pas avec le bon rôle
func RequireRole(role model.Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, userRole, ok := UserFromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentification requise")
			return
		}
		if userRole != role {
			writeError(w, http.StatusForbidden, "action réservée à un autre rôle")
			return
		}
		next(w, r)
	}
}
