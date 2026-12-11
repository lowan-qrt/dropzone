// database.go : ouverture de la base SQLite et création du schéma (tables, contraintes, index).

package database

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // driver SQLite, importé pour son effet de bord
)

// schema décrit les tables de la base (créées au démarrage si absentes).
const schema = `
CREATE TABLE IF NOT EXISTS users (
        id            INTEGER PRIMARY KEY AUTOINCREMENT,
        email         TEXT    NOT NULL UNIQUE,
        password_hash TEXT    NOT NULL,
        role          TEXT    NOT NULL CHECK (role IN ('buyer', 'seller'))
);

CREATE TABLE IF NOT EXISTS drops (
        id          INTEGER PRIMARY KEY AUTOINCREMENT,
        product     TEXT    NOT NULL,
        description TEXT    NOT NULL DEFAULT '',
        price       INTEGER NOT NULL CHECK (price >= 0),
        stock       INTEGER NOT NULL CHECK (stock > 0),
        opens_at    TEXT    NOT NULL,
        closes_at   TEXT    NOT NULL,
        seller_id   INTEGER NOT NULL,
        FOREIGN KEY (seller_id) REFERENCES users(id)
);

CREATE TABLE IF NOT EXISTS orders (
        id            INTEGER PRIMARY KEY AUTOINCREMENT,
        drop_id       INTEGER NOT NULL,
        buyer_id      INTEGER NOT NULL,
        status        TEXT NOT NULL CHECK (status IN ('reserved', 'payment_pending', 'paid', 'payment_failed', 'expired', 'cancelled')),
        reserved_at   TEXT NOT NULL,
        paid_at       TEXT,
        FOREIGN KEY (drop_id) REFERENCES drops(id),
        FOREIGN KEY (buyer_id) REFERENCES users(id)
);

-- Index unique PARTIEL : un acheteur ne peut avoir qu'une commande « active »
-- par drop. Les commandes expirées, annulées ou échouées ne comptent pas, donc
-- il peut racheter. C'est la base qui garantit la règle, même en cas de requêtes simultanées.
CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_one_active_per_buyer
ON orders (drop_id, buyer_id)
WHERE status IN ('reserved', 'payment_pending', 'paid');
`

// Open ouvre la base SQLite et crée les tables si besoin.
//
// # Paramètres
//
//   - path : chemin du fichier de la base (créé s'il n'existe pas)
//
// # Retour
//
// La connexion [sql.DB] (un « pool » : un ensemble de connexions réutilisées,
// sûr à partager entre goroutines), ou une erreur.
// L'appelant doit la fermer avec db.Close().
func Open(path string) (*sql.DB, error) {
	// 1. ouvrir la connexion
	// adresse complète : chemin du fichier + trois réglages
	//   - foreign_keys(1) : active les clés étrangères (SQLite les ignore par défaut :
	//     sans ce réglage, une commande pourrait référencer un drop inexistant)
	//   - busy_timeout(5000) : si la base est occupée, on attend jusqu'à 5 s au lieu
	//     d'échouer tout de suite avec « database is locked »
	//   - _txlock=immediate : une transaction prend le droit d'écrire dès son début
	//     (sinon deux transactions qui passent de la lecture à l'écriture se gênent)
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("ouverture de la base : %w", err)
	}

	// Une seule connexion : SQLite n'accepte qu'un écrivain à la fois, donc les requêtes
	// passent l'une après l'autre au lieu de se disputer le droit d'écrire.
	// À placer APRÈS le test d'erreur : si sql.Open échoue, db vaut nil.
	// Conséquence : ne jamais interroger db pendant qu'une transaction est ouverte
	// dans la même goroutine (la seule connexion est déjà prise : blocage).
	db.SetMaxOpenConns(1)

	// 2. vérifier qu'elle fonctionne (sql.Open seul ne se connecte pas vraiment)
	if err := db.Ping(); err != nil {
		db.Close() // on ne laisse pas la connexion ouverte
		return nil, fmt.Errorf("connexion à la base : %w", err)
	}

	// 3. créer les tables (IF NOT EXISTS : sans effet si elles existent déjà)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("création des tables : %w", err)
	}

	return db, nil
}
