// drop_test.go (service) : tests des règles métier des drops (List, GetByID et statut).

package service

import (
	"context"
	"errors"
	"testing"
	"time" // ajouté : dates d'ouverture et de fermeture des drops de test

	"dropzone/internal/model"
	"dropzone/internal/repository" // ajouté : pour repository.ErrNotFound
)

// fakeDropRepo est un faux repository : il renvoie ce qu'on lui a configuré,
// sans base de données.
type fakeDropRepo struct {
	drops     []model.Drop // ce que List doit renvoyer
	drop      model.Drop   // ajouté : ce que GetByID doit renvoyer
	err       error        // l'erreur que List (et GetByID) doit renvoyer (nil = aucune)
	recu      model.Drop   // ajouté : le drop reçu par Create (pour vérifier le seller_id)
	creations int          // ajouté : nombre d'appels à Create
}

// List satisfait l'interface repository.DropRepository.
func (f *fakeDropRepo) List(ctx context.Context) ([]model.Drop, error) {
	return f.drops, f.err
}

// GetByID satisfait l'interface repository.DropRepository.
func (f *fakeDropRepo) GetByID(ctx context.Context, id int64) (model.Drop, error) {
	return f.drop, f.err
}

// Create satisfait l'interface repository.DropRepository.
// Elle mémorise le drop reçu, compte les appels et renvoie le drop avec l'id 1 (ou l'erreur configurée).
func (f *fakeDropRepo) Create(ctx context.Context, d model.Drop) (model.Drop, error) {
	f.creations++
	f.recu = d
	if f.err != nil {
		return model.Drop{}, f.err
	}
	d.ID = 1
	return d, nil
}

// fakeCompteur est un faux compteur de commandes actives : il renvoie ce qu'on lui a configuré
// et compte ses appels (pour vérifier qu'on ne compte pas les commandes d'un drop inexistant).
type fakeCompteur struct {
	actives int   // nombre de commandes actives à renvoyer
	err     error // erreur à renvoyer (nil = aucune)
	appels  int   // nombre d'appels reçus
}

// CountActive satisfait l'interface ActiveOrderCounter.
func (f *fakeCompteur) CountActive(ctx context.Context, dropID int64) (int, error) {
	f.appels++
	return f.actives, f.err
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
			service := NewDropService(c.repo, &fakeCompteur{}) // modifié : 2e paramètre (List ne compte rien)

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

// dropOuvert renvoie un drop en cours de vente (ouvert depuis 1 h, fermé dans 1 h) avec le stock donné.
// Le service utilise l'heure réelle : les dates sont donc calculées à partir de time.Now().
func dropOuvert(stock int) model.Drop {
	now := time.Now()
	return model.Drop{ID: 1, Stock: stock, OpensAt: now.Add(-time.Hour), ClosesAt: now.Add(time.Hour)}
}

// TestDropService_GetByID_Statut vérifie que le stock restant (stock - commandes actives)
// décide entre live et sold_out.
func TestDropService_GetByID_Statut(t *testing.T) {
	cas := []struct {
		nom     string
		actives int              // commandes actives renvoyées par le faux compteur
		attendu model.DropStatus // statut attendu pour un drop de 5 paires
	}{
		{nom: "aucune commande", actives: 0, attendu: model.StatusLive},
		{nom: "il reste une paire", actives: 4, attendu: model.StatusLive},
		{nom: "toutes les paires prises", actives: 5, attendu: model.StatusSoldOut},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			service := NewDropService(&fakeDropRepo{drop: dropOuvert(5)}, &fakeCompteur{actives: c.actives})

			_, status, err := service.GetByID(context.Background(), 1)
			if err != nil {
				t.Fatalf("GetByID a renvoyé une erreur : %v", err)
			}
			if status != c.attendu {
				t.Errorf("statut %q attendu, %q obtenu", c.attendu, status)
			}
		})
	}
}

// TestDropService_GetByID_Introuvable vérifie que ErrNotFound est transmise telle quelle
// (le handler en fait un 404) et qu'on ne compte pas les commandes d'un drop inexistant.
func TestDropService_GetByID_Introuvable(t *testing.T) {
	compteur := &fakeCompteur{}
	service := NewDropService(&fakeDropRepo{err: repository.ErrNotFound}, compteur)

	_, _, err := service.GetByID(context.Background(), 9999)
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
	if compteur.appels != 0 {
		t.Errorf("CountActive ne doit pas être appelé pour un drop inexistant (%d appel(s))", compteur.appels)
	}
}

// TestDropService_GetByID_ErreurComptage vérifie qu'une panne du comptage est remontée
// (le handler en fait un 500 générique), sans statut calculé sur un stock faux.
func TestDropService_GetByID_ErreurComptage(t *testing.T) {
	erreurBase := errors.New("base indisponible")
	service := NewDropService(&fakeDropRepo{drop: dropOuvert(5)}, &fakeCompteur{err: erreurBase})

	_, _, err := service.GetByID(context.Background(), 1)
	if !errors.Is(err, erreurBase) {
		t.Fatalf("l'erreur du comptage devrait être transmise, obtenu : %v", err)
	}
}

// TestDropService_Create_Validation vérifie chaque règle : une donnée invalide donne
// une *DropValidationError, et le repository n'est jamais appelé.
func TestDropService_Create_Validation(t *testing.T) {
	valide := dropOuvert(5)
	valide.Product = "Sneaker"
	valide.Price = 15000

	cas := []struct {
		nom      string
		modifier func(d *model.Drop) // ce qu'on casse dans le drop valide
	}{
		{"produit vide", func(d *model.Drop) { d.Product = "" }},
		{"produit fait d'espaces", func(d *model.Drop) { d.Product = "   " }},
		{"prix négatif", func(d *model.Drop) { d.Price = -1 }},
		{"stock nul", func(d *model.Drop) { d.Stock = 0 }},
		{"stock négatif", func(d *model.Drop) { d.Stock = -3 }},
		{"fermeture égale à l'ouverture", func(d *model.Drop) { d.ClosesAt = d.OpensAt }},
		{"fermeture avant l'ouverture", func(d *model.Drop) { d.ClosesAt = d.OpensAt.Add(-time.Hour) }},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			repo := &fakeDropRepo{}
			service := NewDropService(repo, &fakeCompteur{})

			d := valide // copie : chaque cas part du drop valide
			c.modifier(&d)

			_, err := service.Create(context.Background(), 1, d)

			// errors.As : l'erreur est-elle une *DropValidationError ? (→ 422 dans le handler)
			var errValidation *DropValidationError
			if !errors.As(err, &errValidation) {
				t.Fatalf("une DropValidationError était attendue, obtenu : %v", err)
			}
			if repo.creations != 0 {
				t.Errorf("le repository ne doit pas être appelé pour un drop invalide (%d appel(s))", repo.creations)
			}
		})
	}
}

// TestDropService_Create_Succes vérifie que le seller_id vient du paramètre (le jeton),
// et pas du drop envoyé par le client.
func TestDropService_Create_Succes(t *testing.T) {
	repo := &fakeDropRepo{}
	service := NewDropService(repo, &fakeCompteur{})

	d := dropOuvert(5)
	d.Product = "Sneaker"
	d.Price = 0     // prix 0 autorisé (règle : prix ≥ 0)
	d.SellerID = 99 // tentative du client de se faire passer pour un autre vendeur

	cree, err := service.Create(context.Background(), 7, d)
	if err != nil {
		t.Fatalf("Create a renvoyé une erreur : %v", err)
	}
	if repo.recu.SellerID != 7 {
		t.Errorf("seller_id %d attendu (celui du jeton), %d transmis au repository", 7, repo.recu.SellerID)
	}
	if cree.ID != 1 {
		t.Errorf("id 1 attendu, obtenu %d", cree.ID)
	}
}

// TestDropService_Create_ErreurRepository vérifie que l'erreur du repository est transmise
// (le handler en fera un 500 générique).
func TestDropService_Create_ErreurRepository(t *testing.T) {
	erreurBase := errors.New("base indisponible")
	service := NewDropService(&fakeDropRepo{err: erreurBase}, &fakeCompteur{})

	d := dropOuvert(5)
	d.Product = "Sneaker"

	_, err := service.Create(context.Background(), 1, d)
	if !errors.Is(err, erreurBase) {
		t.Fatalf("l'erreur du repository devrait être transmise, obtenu : %v", err)
	}
}
