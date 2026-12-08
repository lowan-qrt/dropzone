package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"dropzone/internal/model"
)

// fakeDropService est un faux service : il renvoie ce qu'on lui a configuré,
// sans passer par le repository ni la base.
type fakeDropService struct {
	drops []model.Drop // ce que List doit renvoyer
	err   error        // l'erreur que List doit renvoyer (nil = aucune)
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
