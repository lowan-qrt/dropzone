// user.go (repository) : accès aux utilisateurs en base (requêtes SQL).

package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"dropzone/internal/model"
)

// ErrEmailTaken : l'e-mail existe déjà en base (le service répondra 409).
var ErrEmailTaken = errors.New("e-mail déjà utilisé")

// ------------------------------------------------------------------------
// 1. L'INTERFACE : le contrat (liste des opérations), sans aucun code.
//    Le service dépend de cette interface, jamais de SQLite directement.
// ------------------------------------------------------------------------

// UserRepository décrit l'accès aux utilisateurs en base.
type UserRepository interface {
	// Create enregistre un utilisateur et le renvoie avec son ID.
	Create(ctx context.Context, u model.User) (model.User, error)
	// GetByEmail renvoie l'utilisateur qui a cet e-mail (ErrNotFound sinon).
	GetByEmail(ctx context.Context, email string) (model.User, error)
}

// ------------------------------------------------------------------------
// 2. LA STRUCTURE : l'implémentation SQLite du contrat.
//    Elle ne contient que la connexion à la base.
// ------------------------------------------------------------------------

// SQLiteUserRepository implémente UserRepository avec une base SQLite.
type SQLiteUserRepository struct {
	db *sql.DB // connexion à la base, ouverte au démarrage
}

// Vérification à la compilation : la structure respecte bien l'interface.
var _ UserRepository = (*SQLiteUserRepository)(nil)

// ------------------------------------------------------------------------
// 3. LE CONSTRUCTEUR : la fonction qui crée la structure.
//    Appelé une seule fois, au démarrage, dans main().
// ------------------------------------------------------------------------

// NewSQLiteUserRepository crée un repository branché sur la connexion donnée.
//
// # Paramètres
//
//   - db : connexion ouverte par database.Open (partagée, jamais fermée ici)
func NewSQLiteUserRepository(db *sql.DB) *SQLiteUserRepository {
	return &SQLiteUserRepository{db: db}
}

// ------------------------------------------------------------------------
// 4. LES MÉTHODES : les opérations du contrat, avec le vrai SQL.
//    Le récepteur (r *SQLiteUserRepository) les attache à la structure.
// ------------------------------------------------------------------------

// Create enregistre un utilisateur.
//
// # Paramètres
//
//   - ctx : contexte de la requête (annulée si le client se déconnecte)
//   - u   : utilisateur à créer (PasswordHash déjà calculé par le service)
//
// # Retour
//
// L'utilisateur avec son ID, ErrEmailTaken si l'e-mail existe déjà,
// ou une autre erreur si l'écriture échoue.
func (r *SQLiteUserRepository) Create(ctx context.Context, u model.User) (model.User, error) {
	// ExecContext sert aux INSERT/UPDATE (on n'attend pas de lignes en retour).
	// Les ? sont remplis par le driver : les valeurs restent séparées du SQL.
	result, err := r.db.ExecContext(ctx,
		`INSERT INTO users (email, password_hash, role) VALUES (?, ?, ?)`,
		u.Email, u.PasswordHash, u.Role)
	if err != nil {
		// La colonne email est UNIQUE : la base refuse le doublon.
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.User{}, ErrEmailTaken
		}
		return model.User{}, fmt.Errorf("création de l'utilisateur : %w", err)
	}

	// L'ID est choisi par la base (AUTOINCREMENT) : on le relit.
	id, err := result.LastInsertId()
	if err != nil {
		return model.User{}, fmt.Errorf("lecture de l'id créé : %w", err)
	}
	u.ID = id
	return u, nil
}

// GetByEmail cherche un utilisateur par son e-mail (utilisé au login).
//
// # Paramètres
//
//   - ctx   : contexte de la requête
//   - email : e-mail recherché
//
// # Retour
//
// L'utilisateur trouvé, ErrNotFound s'il n'existe pas, ou une autre erreur.
func (r *SQLiteUserRepository) GetByEmail(ctx context.Context, email string) (model.User, error) {
	var u model.User

	// Une seule ligne attendue : QueryRowContext puis Scan remplit u champ par champ.
	err := r.db.QueryRowContext(ctx,
		`SELECT id, email, password_hash, role FROM users WHERE email = ?`,
		email).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role)

	// Aucune ligne : ce n'est pas une panne, c'est "introuvable".
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, ErrNotFound
	}
	if err != nil {
		return model.User{}, fmt.Errorf("recherche de l'utilisateur : %w", err)
	}
	return u, nil
}
