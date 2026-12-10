// order_test.go (handler) : tests HTTP de la création de commande (codes, JSON, identité).

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"dropzone/internal/model"
	"dropzone/internal/repository"
)

// fakeOrderService est un faux service : il renvoie ce qu'on lui a configuré
// et retient ce que le handler lui a transmis.
type fakeOrderService struct {
	order   model.Order // ce que Reserve doit renvoyer
	err     error       // l'erreur que Reserve doit renvoyer (nil = aucune)
	appels  int         // nombre d'appels reçus
	dropID  int64       // dernier drop reçu
	buyerID int64       // dernier acheteur reçu
}

// Reserve satisfait l'interface OrderService du handler.
func (f *fakeOrderService) Reserve(ctx context.Context, dropID, buyerID int64) (model.Order, error) {
	f.appels++
	f.dropID, f.buyerID = dropID, buyerID
	return f.order, f.err
}

// appelerCreate simule POST /drops/{id}/orders et renvoie la réponse enregistrée.
//
// # Paramètres
//
//   - h         : le handler à tester
//   - idDansURL : valeur de {id} dans l'URL (peut être illisible, ex. "abc")
//   - connecte  : true = l'acheteur 7 est dans le contexte, comme après RequireAuth
func appelerCreate(h *OrderHandler, idDansURL string, connecte bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/drops/"+idDansURL+"/orders", nil)
	// Ici on appelle le handler directement, sans routeur : personne ne remplit {id}.
	// SetPathValue le fait à la main, comme le routeur le ferait.
	req.SetPathValue("id", idDansURL)
	if connecte {
		req = req.WithContext(ContextWithUser(req.Context(), 7, model.RoleBuyer))
	}
	rec := httptest.NewRecorder()
	h.Create(rec, req)
	return rec
}

// TestOrderHandler_Create_Succes vérifie le 201, la commande en JSON,
// et que l'acheteur transmis au service est celui du jeton (7).
func TestOrderHandler_Create_Succes(t *testing.T) {
	service := &fakeOrderService{order: model.Order{ID: 42, DropID: 3, BuyerID: 7, Status: model.StatusReserved}}
	h := NewOrderHandler(service)

	rec := appelerCreate(h, "3", true)

	if rec.Code != http.StatusCreated {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusCreated, rec.Code)
	}
	var order model.Order
	if err := json.NewDecoder(rec.Body).Decode(&order); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if order.ID != 42 || order.Status != model.StatusReserved {
		t.Errorf("commande inattendue : %+v", order)
	}
	// Le drop vient de l'URL, l'acheteur du contexte (jamais du corps de la requête).
	if service.dropID != 3 || service.buyerID != 7 {
		t.Errorf("service appelé avec drop %d / acheteur %d, attendu 3 / 7", service.dropID, service.buyerID)
	}
}

// TestOrderHandler_Create_Erreurs vérifie le code HTTP de chaque erreur de réservation.
func TestOrderHandler_Create_Erreurs(t *testing.T) {
	cas := []struct {
		nom     string
		err     error // l'erreur que le faux service renvoie
		attendu int   // le code HTTP attendu
	}{
		{"drop inexistant", repository.ErrDropNotFound, http.StatusNotFound},
		{"épuisé", repository.ErrSoldOut, http.StatusConflict},
		{"pas encore ouvert", repository.ErrNotOpenYet, http.StatusConflict},
		{"vente terminée", repository.ErrDropClosed, http.StatusConflict},
		{"déjà commandé", repository.ErrAlreadyOrdered, http.StatusConflict},
		{"erreur technique", errors.New("table orders introuvable"), http.StatusInternalServerError},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			h := NewOrderHandler(&fakeOrderService{err: c.err})

			rec := appelerCreate(h, "3", true)

			if rec.Code != c.attendu {
				t.Fatalf("code %d attendu, %d obtenu", c.attendu, rec.Code)
			}
			// Toutes les erreurs ont la même forme JSON (APIError), sans détail interne.
			var apiErr APIError
			if err := json.NewDecoder(rec.Body).Decode(&apiErr); err != nil {
				t.Fatalf("JSON invalide : %v", err)
			}
			if apiErr.Message == "table orders introuvable" {
				t.Error("le message interne ne doit pas être renvoyé au client")
			}
		})
	}
}

// TestOrderHandler_Create_SansUtilisateur vérifie qu'une requête sans identité
// est refusée (401) avant même d'appeler le service.
func TestOrderHandler_Create_SansUtilisateur(t *testing.T) {
	service := &fakeOrderService{}
	h := NewOrderHandler(service)

	rec := appelerCreate(h, "3", false)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusUnauthorized, rec.Code)
	}
	if service.appels != 0 {
		t.Error("le service ne doit pas être appelé sans utilisateur")
	}
}

// TestOrderHandler_Create_IdentifiantIllisible vérifie qu'un {id} illisible (texte, zéro,
// négatif) donne 404, comme GET /drops/{id}, sans appeler le service.
func TestOrderHandler_Create_IdentifiantIllisible(t *testing.T) {
	for _, id := range []string{"abc", "0", "-3"} {
		t.Run(id, func(t *testing.T) {
			service := &fakeOrderService{}
			h := NewOrderHandler(service)

			rec := appelerCreate(h, id, true)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("code %d attendu, %d obtenu", http.StatusNotFound, rec.Code)
			}
			if service.appels != 0 {
				t.Error("le service ne doit pas être appelé avec un identifiant illisible")
			}
		})
	}
}
