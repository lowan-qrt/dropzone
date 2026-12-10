// drop_test.go (handler) : tests des routes HTTP des drops (GET /drops, GET /drops/{id}).
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"dropzone/internal/model"
	"dropzone/internal/repository" // ajouté : pour repository.ErrNotFound dans les tests de GetByID
)

// fakeDropService est un faux service : il renvoie ce qu'on lui a configuré,
// sans passer par le repository ni la base.
type fakeDropService struct {
	drops  []model.Drop     // ce que List doit renvoyer
	drop   model.Drop       // ajouté : ce que GetByID doit renvoyer
	status model.DropStatus // ajouté : le statut que GetByID doit renvoyer
	err    error            // l'erreur que List (et GetByID) doit renvoyer (nil = aucune)
}

// List satisfait l'interface DropService du handler.
func (f *fakeDropService) List(ctx context.Context) ([]model.Drop, error) {
	return f.drops, f.err
}

// TestDropHandler_List_Succes vérifie le code 200 et le JSON renvoyé.
func TestDropHandler_List_Succes(t *testing.T) {
	h := NewDropHandler(&fakeDropService{drops: []model.Drop{{ID: 1}, {ID: 2}}})

	// Fausse requête + enregistreur qui capture la réponse
	req := httptest.NewRequest(http.MethodGet, "/drops", nil)
	rec := httptest.NewRecorder()

	h.List(rec, req) // appel direct du handler, sans serveur

	if rec.Code != http.StatusOK {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusOK, rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type %q attendu, %q obtenu", "application/json", ct)
	}

	// On décode le corps JSON pour vérifier le nombre de drops
	var drops []model.Drop
	if err := json.NewDecoder(rec.Body).Decode(&drops); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if len(drops) != 2 {
		t.Errorf("2 drops attendus, %d obtenu(s)", len(drops))
	}
}

// TestDropHandler_List_ErreurService vérifie qu'une panne du service donne un 500
// sans exposer le détail technique au client.
func TestDropHandler_List_ErreurService(t *testing.T) {
	h := NewDropHandler(&fakeDropService{err: errors.New("table drops introuvable")})

	req := httptest.NewRequest(http.MethodGet, "/drops", nil)
	rec := httptest.NewRecorder()

	h.List(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusInternalServerError, rec.Code)
	}

	// Le corps doit être une APIError, sans le message interne de l'erreur
	var apiErr APIError
	if err := json.NewDecoder(rec.Body).Decode(&apiErr); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if apiErr.Message == "table drops introuvable" {
		t.Error("le message interne ne doit pas être renvoyé au client")
	}
}

// GetByID satisfait l'interface DropService du handler (méthode ajoutée à l'étape A7).
func (f *fakeDropService) GetByID(ctx context.Context, id int64) (model.Drop, model.DropStatus, error) {
	return f.drop, f.status, f.err
}

// TestDropHandler_GetByID_Succes vérifie le code 200, le drop et son champ "status".
func TestDropHandler_GetByID_Succes(t *testing.T) {
	h := NewDropHandler(&fakeDropService{drop: model.Drop{ID: 1}, status: model.StatusLive})

	req := httptest.NewRequest(http.MethodGet, "/drops/1", nil)
	// Sans routeur, PathValue serait vide : on fournit l'{id} à la main.
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()

	h.GetByID(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusOK, rec.Code)
	}

	// On ne décode que les champs à vérifier : l'id et le statut.
	var corps struct {
		ID     int64            `json:"id"`
		Status model.DropStatus `json:"status"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&corps); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if corps.ID != 1 || corps.Status != model.StatusLive {
		t.Errorf("attendu id 1 et statut %q, obtenu id %d et statut %q", model.StatusLive, corps.ID, corps.Status)
	}
}

// TestDropHandler_GetByID_IdInvalide vérifie qu'un id qui n'est pas un nombre donne un 404.
func TestDropHandler_GetByID_IdInvalide(t *testing.T) {
	h := NewDropHandler(&fakeDropService{})

	req := httptest.NewRequest(http.MethodGet, "/drops/abc", nil)
	req.SetPathValue("id", "abc")
	rec := httptest.NewRecorder()

	h.GetByID(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusNotFound, rec.Code)
	}
}

// TestDropHandler_GetByID_Introuvable vérifie que ErrNotFound du service donne un 404.
func TestDropHandler_GetByID_Introuvable(t *testing.T) {
	h := NewDropHandler(&fakeDropService{err: repository.ErrNotFound})

	req := httptest.NewRequest(http.MethodGet, "/drops/9999", nil)
	req.SetPathValue("id", "9999")
	rec := httptest.NewRecorder()

	h.GetByID(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusNotFound, rec.Code)
	}
}

// TestDropHandler_GetByID_ErreurService vérifie qu'une panne donne un 500
// sans exposer le détail technique au client (même règle que pour List).
func TestDropHandler_GetByID_ErreurService(t *testing.T) {
	h := NewDropHandler(&fakeDropService{err: errors.New("table drops introuvable")})

	req := httptest.NewRequest(http.MethodGet, "/drops/1", nil)
	req.SetPathValue("id", "1")
	rec := httptest.NewRecorder()

	h.GetByID(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code %d attendu, %d obtenu", http.StatusInternalServerError, rec.Code)
	}

	var apiErr APIError
	if err := json.NewDecoder(rec.Body).Decode(&apiErr); err != nil {
		t.Fatalf("JSON invalide : %v", err)
	}
	if apiErr.Message == "table drops introuvable" {
		t.Error("le message interne ne doit pas être renvoyé au client")
	}
}
