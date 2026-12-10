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
	"dropzone/internal/service"
)

// fakeOrderService est un faux service : il renvoie ce qu'on lui a configuré
// et retient ce que le handler lui a transmis.
type fakeOrderService struct {
	order   model.Order // ce que Reserve doit renvoyer
	err     error       // l'erreur que Reserve doit renvoyer (nil = aucune)
	appels  int         // nombre d'appels reçus
	dropID  int64       // dernier drop reçu
	buyerID int64       // dernier acheteur reçu
	orderID int64       // dernière commande reçue (Cancel)

	stats model.DropStats // ce que Stats doit renvoyer
}

// Reserve satisfait l'interface OrderService du handler.
func (f *fakeOrderService) Reserve(ctx context.Context, dropID, buyerID int64) (model.Order, error) {
	f.appels++
	f.dropID, f.buyerID = dropID, buyerID
	return f.order, f.err
}

// Stats satisfait l'interface OrderService du handler.
func (f *fakeOrderService) Stats(ctx context.Context, dropID, sellerID int64) (model.DropStats, error) {
	f.appels++
	f.dropID, f.buyerID = dropID, sellerID // buyerID retient ici le vendeur reçu
	return f.stats, f.err
}

// Pay satisfait l'interface OrderService du handler.
func (f *fakeOrderService) Pay(ctx context.Context, orderID, buyerID int64) (model.Order, error) {
	f.appels++
	f.orderID, f.buyerID = orderID, buyerID
	return f.order, f.err
}

// Get satisfait l'interface OrderService du handler.
func (f *fakeOrderService) Get(ctx context.Context, orderID, buyerID int64) (model.Order, error) {
	f.appels++
	f.orderID, f.buyerID = orderID, buyerID
	return f.order, f.err
}

// Cancel satisfait l'interface OrderService du handler.
func (f *fakeOrderService) Cancel(ctx context.Context, orderID, buyerID int64) (model.Order, error) {
	f.appels++
	f.orderID, f.buyerID = orderID, buyerID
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

// appelerCancel simule POST /orders/{id}/cancel et renvoie la réponse enregistrée.
//
// # Paramètres
//
//   - h         : le handler à tester
//   - idDansURL : valeur de {id} dans l'URL
//   - connecte  : true = l'acheteur 7 est dans le contexte, comme après RequireAuth
func appelerCancel(h *OrderHandler, idDansURL string, connecte bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/orders/"+idDansURL+"/cancel", nil)
	req.SetPathValue("id", idDansURL)
	if connecte {
		req = req.WithContext(ContextWithUser(req.Context(), 7, model.RoleBuyer))
	}
	rec := httptest.NewRecorder()
	h.Cancel(rec, req)
	return rec
}

// TestOrderHandler_Cancel_Succes vérifie le 200, la commande annulée en JSON,
// et que la commande de l'URL et l'acheteur du jeton arrivent au service.
func TestOrderHandler_Cancel_Succes(t *testing.T) {
	service := &fakeOrderService{order: model.Order{ID: 5, BuyerID: 7, Status: model.StatusCancelled}}
	h := NewOrderHandler(service)

	rec := appelerCancel(h, "5", true)

	if rec.Code != http.StatusOK {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusOK, rec.Code)
	}
	var order model.Order
	if err := json.NewDecoder(rec.Body).Decode(&order); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if order.Status != model.StatusCancelled {
		t.Errorf("statut %q attendu, %q obtenu", model.StatusCancelled, order.Status)
	}
	if service.orderID != 5 || service.buyerID != 7 {
		t.Errorf("service appelé avec commande %d / acheteur %d, attendu 5 / 7", service.orderID, service.buyerID)
	}
}

// TestOrderHandler_Cancel_Erreurs vérifie le code HTTP de chaque erreur d'annulation.
func TestOrderHandler_Cancel_Erreurs(t *testing.T) {
	cas := []struct {
		nom     string
		err     error
		attendu int
	}{
		{"commande inexistante", repository.ErrNotFound, http.StatusNotFound},
		{"commande d'un autre acheteur", service.ErrNotOrderOwner, http.StatusForbidden},
		{"statut incompatible", service.ErrOrderStatusConflict, http.StatusConflict},
		{"erreur technique", errors.New("table orders introuvable"), http.StatusInternalServerError},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			h := NewOrderHandler(&fakeOrderService{err: c.err})

			rec := appelerCancel(h, "5", true)

			if rec.Code != c.attendu {
				t.Fatalf("code %d attendu, %d obtenu", c.attendu, rec.Code)
			}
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

// TestOrderHandler_Cancel_SansUtilisateurEtIdIllisible vérifie le 401 sans identité et le 404
// pour un {id} illisible (texte, zéro, négatif), sans jamais appeler le service.
func TestOrderHandler_Cancel_SansUtilisateurEtIdIllisible(t *testing.T) {
	service := &fakeOrderService{}
	h := NewOrderHandler(service)

	if rec := appelerCancel(h, "5", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("sans utilisateur : code %d attendu, %d obtenu", http.StatusUnauthorized, rec.Code)
	}
	for _, id := range []string{"abc", "0", "-3"} {
		if rec := appelerCancel(h, id, true); rec.Code != http.StatusNotFound {
			t.Errorf("id %q : code %d attendu, %d obtenu", id, http.StatusNotFound, rec.Code)
		}
	}
	if service.appels != 0 {
		t.Error("le service ne doit jamais être appelé dans ces cas")
	}
}

// appelerPay simule POST /orders/{id}/pay et renvoie la réponse enregistrée.
//
// # Paramètres
//
//   - h         : le handler à tester
//   - idDansURL : valeur de {id} dans l'URL
//   - connecte  : true = l'acheteur 7 est dans le contexte, comme après RequireAuth
func appelerPay(h *OrderHandler, idDansURL string, connecte bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/orders/"+idDansURL+"/pay", nil)
	req.SetPathValue("id", idDansURL)
	if connecte {
		req = req.WithContext(ContextWithUser(req.Context(), 7, model.RoleBuyer))
	}
	rec := httptest.NewRecorder()
	h.Pay(rec, req)
	return rec
}

// TestOrderHandler_Pay_Succes vérifie le 202 Accepted, la commande en payment_pending,
// et que la commande de l'URL et l'acheteur du jeton arrivent au service.
func TestOrderHandler_Pay_Succes(t *testing.T) {
	service := &fakeOrderService{order: model.Order{ID: 5, BuyerID: 7, Status: model.StatusPaymentPending}}
	h := NewOrderHandler(service)

	rec := appelerPay(h, "5", true)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusAccepted, rec.Code)
	}
	var order model.Order
	if err := json.NewDecoder(rec.Body).Decode(&order); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if order.Status != model.StatusPaymentPending {
		t.Errorf("statut %q attendu, %q obtenu", model.StatusPaymentPending, order.Status)
	}
	if service.orderID != 5 || service.buyerID != 7 {
		t.Errorf("service appelé avec commande %d / acheteur %d, attendu 5 / 7", service.orderID, service.buyerID)
	}
}

// TestOrderHandler_Pay_Erreurs vérifie le code HTTP de chaque erreur de paiement.
func TestOrderHandler_Pay_Erreurs(t *testing.T) {
	cas := []struct {
		nom     string
		err     error
		attendu int
	}{
		{"commande inexistante", repository.ErrNotFound, http.StatusNotFound},
		{"commande d'un autre acheteur", service.ErrNotOrderOwner, http.StatusForbidden},
		{"statut incompatible", service.ErrOrderStatusConflict, http.StatusConflict},
		{"file de paiement saturée", service.ErrPaymentBusy, http.StatusServiceUnavailable},
		{"erreur technique", errors.New("table orders introuvable"), http.StatusInternalServerError},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			h := NewOrderHandler(&fakeOrderService{err: c.err})

			rec := appelerPay(h, "5", true)

			if rec.Code != c.attendu {
				t.Fatalf("code %d attendu, %d obtenu", c.attendu, rec.Code)
			}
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

// TestOrderHandler_Pay_SansUtilisateurEtIdIllisible vérifie le 401 sans identité et le 404
// pour un {id} illisible (texte, zéro, négatif), sans jamais appeler le service.
func TestOrderHandler_Pay_SansUtilisateurEtIdIllisible(t *testing.T) {
	service := &fakeOrderService{}
	h := NewOrderHandler(service)

	if rec := appelerPay(h, "5", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("sans utilisateur : code %d attendu, %d obtenu", http.StatusUnauthorized, rec.Code)
	}
	for _, id := range []string{"abc", "0", "-3"} {
		if rec := appelerPay(h, id, true); rec.Code != http.StatusNotFound {
			t.Errorf("id %q : code %d attendu, %d obtenu", id, http.StatusNotFound, rec.Code)
		}
	}
	if service.appels != 0 {
		t.Error("le service ne doit jamais être appelé dans ces cas")
	}
}

// appelerStats simule GET /drops/{id}/stats et renvoie la réponse enregistrée.
//
// # Paramètres
//
//   - h         : le handler à tester
//   - idDansURL : valeur de {id} dans l'URL
//   - connecte  : true = le vendeur 7 est dans le contexte, comme après RequireAuth
func appelerStats(h *OrderHandler, idDansURL string, connecte bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/drops/"+idDansURL+"/stats", nil)
	req.SetPathValue("id", idDansURL)
	if connecte {
		req = req.WithContext(ContextWithUser(req.Context(), 7, model.RoleSeller))
	}
	rec := httptest.NewRecorder()
	h.DropStats(rec, req)
	return rec
}

// TestOrderHandler_DropStats_Succes vérifie le 200, les six champs du sujet en JSON
// (et rien d'autre : le vendeur interne ne doit pas fuiter), et les identifiants transmis.
func TestOrderHandler_DropStats_Succes(t *testing.T) {
	service := &fakeOrderService{stats: model.DropStats{
		SellerID: 7, Stock: 10, Reserved: 1, PaymentPending: 1, Paid: 2, Remaining: 6, Revenue: 20000,
	}}
	h := NewOrderHandler(service)

	rec := appelerStats(h, "3", true)

	if rec.Code != http.StatusOK {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusOK, rec.Code)
	}
	var corps map[string]int
	if err := json.NewDecoder(rec.Body).Decode(&corps); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	attendu := map[string]int{"stock": 10, "reserved": 1, "payment_pending": 1, "paid": 2, "remaining": 6, "revenue": 20000}
	if len(corps) != len(attendu) {
		t.Errorf("%d champs attendus, %d obtenus : %v", len(attendu), len(corps), corps)
	}
	for cle, valeur := range attendu {
		if corps[cle] != valeur {
			t.Errorf("champ %q : %d attendu, %d obtenu", cle, valeur, corps[cle])
		}
	}
	if service.dropID != 3 || service.buyerID != 7 {
		t.Errorf("service appelé avec drop %d / vendeur %d, attendu 3 / 7", service.dropID, service.buyerID)
	}
}

// TestOrderHandler_DropStats_Erreurs vérifie le code HTTP de chaque erreur.
func TestOrderHandler_DropStats_Erreurs(t *testing.T) {
	cas := []struct {
		nom     string
		err     error
		attendu int
	}{
		{"drop inexistant", repository.ErrDropNotFound, http.StatusNotFound},
		{"drop d'un autre vendeur", service.ErrNotDropSeller, http.StatusForbidden},
		{"erreur technique", errors.New("table drops introuvable"), http.StatusInternalServerError},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			h := NewOrderHandler(&fakeOrderService{err: c.err})

			rec := appelerStats(h, "3", true)

			if rec.Code != c.attendu {
				t.Fatalf("code %d attendu, %d obtenu", c.attendu, rec.Code)
			}
			var apiErr APIError
			if err := json.NewDecoder(rec.Body).Decode(&apiErr); err != nil {
				t.Fatalf("JSON invalide : %v", err)
			}
			if apiErr.Message == "table drops introuvable" {
				t.Error("le message interne ne doit pas être renvoyé au client")
			}
		})
	}
}

// TestOrderHandler_DropStats_SansUtilisateurEtIdIllisible vérifie le 401 sans identité et le 404
// pour un {id} illisible (texte, zéro, négatif), sans jamais appeler le service.
func TestOrderHandler_DropStats_SansUtilisateurEtIdIllisible(t *testing.T) {
	service := &fakeOrderService{}
	h := NewOrderHandler(service)

	if rec := appelerStats(h, "3", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("sans utilisateur : code %d attendu, %d obtenu", http.StatusUnauthorized, rec.Code)
	}
	for _, id := range []string{"abc", "0", "-3"} {
		if rec := appelerStats(h, id, true); rec.Code != http.StatusNotFound {
			t.Errorf("id %q : code %d attendu, %d obtenu", id, http.StatusNotFound, rec.Code)
		}
	}
	if service.appels != 0 {
		t.Error("le service ne doit jamais être appelé dans ces cas")
	}
}

// appelerGet simule GET /orders/{id} et renvoie la réponse enregistrée.
//
// # Paramètres
//
//   - h         : le handler à tester
//   - idDansURL : valeur de {id} dans l'URL
//   - connecte  : true = l'acheteur 7 est dans le contexte, comme après RequireAuth
func appelerGet(h *OrderHandler, idDansURL string, connecte bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/orders/"+idDansURL, nil)
	req.SetPathValue("id", idDansURL)
	if connecte {
		req = req.WithContext(ContextWithUser(req.Context(), 7, model.RoleBuyer))
	}
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	return rec
}

// TestOrderHandler_Get_Succes vérifie le 200, la commande en JSON, et que la commande de l'URL
// et l'acheteur du jeton arrivent au service.
func TestOrderHandler_Get_Succes(t *testing.T) {
	service := &fakeOrderService{order: model.Order{ID: 5, DropID: 1, BuyerID: 7, Status: model.StatusPaid}}
	h := NewOrderHandler(service)

	rec := appelerGet(h, "5", true)

	if rec.Code != http.StatusOK {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusOK, rec.Code)
	}
	var order model.Order
	if err := json.NewDecoder(rec.Body).Decode(&order); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if order.ID != 5 || order.Status != model.StatusPaid {
		t.Errorf("commande inattendue : %+v", order)
	}
	if service.orderID != 5 || service.buyerID != 7 {
		t.Errorf("service appelé avec commande %d / acheteur %d, attendu 5 / 7", service.orderID, service.buyerID)
	}
}

// TestOrderHandler_Get_Erreurs vérifie le code HTTP de chaque erreur de lecture.
func TestOrderHandler_Get_Erreurs(t *testing.T) {
	cas := []struct {
		nom     string
		err     error
		attendu int
	}{
		{"commande inexistante", repository.ErrNotFound, http.StatusNotFound},
		{"commande d'un autre acheteur", service.ErrNotOrderOwner, http.StatusForbidden},
		{"erreur technique", errors.New("table orders introuvable"), http.StatusInternalServerError},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			h := NewOrderHandler(&fakeOrderService{err: c.err})

			rec := appelerGet(h, "5", true)

			if rec.Code != c.attendu {
				t.Fatalf("code %d attendu, %d obtenu", c.attendu, rec.Code)
			}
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

// TestOrderHandler_Get_SansUtilisateurEtIdIllisible vérifie le 401 sans identité et le 404
// pour un {id} illisible (texte, zéro, négatif), sans jamais appeler le service.
func TestOrderHandler_Get_SansUtilisateurEtIdIllisible(t *testing.T) {
	service := &fakeOrderService{}
	h := NewOrderHandler(service)

	if rec := appelerGet(h, "5", false); rec.Code != http.StatusUnauthorized {
		t.Errorf("sans utilisateur : code %d attendu, %d obtenu", http.StatusUnauthorized, rec.Code)
	}
	for _, id := range []string{"abc", "0", "-3"} {
		if rec := appelerGet(h, id, true); rec.Code != http.StatusNotFound {
			t.Errorf("id %q : code %d attendu, %d obtenu", id, http.StatusNotFound, rec.Code)
		}
	}
	if service.appels != 0 {
		t.Error("le service ne doit jamais être appelé dans ces cas")
	}
}
