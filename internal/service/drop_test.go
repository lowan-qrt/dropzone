package service

import (
	"context"
	"errors"
	"testing"

	"dropzone/internal/model"
)

// fakeDropRepo est un faux repository : il renvoie ce qu'on lui a configuré,
// sans base de données.
type fakeDropRepo struct {
	drops []model.Drop // ce que List doit renvoyer
	err   error        // l'erreur que List doit renvoyer (nil = aucune)
}

// List satisfait l'interface repository.DropRepository.
func (f *fakeDropRepo) List(ctx context.Context) ([]model.Drop, error) {
	return f.drops, f.err
}

// TestDropService_List est un test « en table » : un tableau de cas, parcouru par une boucle.
func TestDropService_List(t *testing.T) {
	erreurBase := errors.New("base indisponible")

	cas := []struct {
		nom     string        // nom du cas, affiché dans le résultat
		repo    *fakeDropRepo // le faux repository configuré
		attendu int           // nombre de drops attendu
		erreur  bool          // une erreur est-elle attendue ?
	}{
		{
			nom:     "deux drops",
			repo:    &fakeDropRepo{drops: []model.Drop{{ID: 1}, {ID: 2}}},
			attendu: 2,
		},
		{
			nom:     "aucun drop",
			repo:    &fakeDropRepo{drops: []model.Drop{}},
			attendu: 0,
		},
		{
			nom:    "erreur du repository",
			repo:   &fakeDropRepo{err: erreurBase},
			erreur: true,
		},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			service := NewDropService(c.repo)

			drops, err := service.List(context.Background())

			// (err != nil) : une erreur est survenue ; c.erreur : on en attendait une
			if (err != nil) != c.erreur {
				t.Fatalf("erreur obtenue : %v, erreur attendue : %v", err, c.erreur)
			}
			// L'erreur du repository doit être transmise telle quelle par le service
			if c.erreur && !errors.Is(err, erreurBase) {
				t.Errorf("l'erreur du repository devrait être transmise, obtenu : %v", err)
			}
			if len(drops) != c.attendu {
				t.Errorf("%d drop(s) attendu(s), %d obtenu(s)", c.attendu, len(drops))
			}
		})
	}
}

// GetByID satisfait l'interface repository.DropRepository.
// Le service ne l'utilise pas encore : elle renvoie un drop vide, sans erreur.
// Elle sera complétée quand on testera DropService.GetByID.
func (f *fakeDropRepo) GetByID(ctx context.Context, id int64) (model.Drop, error) {
	return model.Drop{}, nil
}
