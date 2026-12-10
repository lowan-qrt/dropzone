# DropZone

API REST de **ventes flash** (« drops ») en Go : un vendeur met en vente un nombre limité de paires, des centaines d'acheteurs se ruent dessus en même temps, et le serveur garantit qu'**il n'y a jamais de survente**.

- Go et sa bibliothèque standard (`net/http`, pas de framework web), SQLite.
- Architecture en couches : handlers HTTP → services (règles métier) → repositories (SQL), reliés par des interfaces.
- Authentification par JWT, mots de passe hachés avec bcrypt, deux rôles : `buyer` et `seller`.
- Paiement asynchrone par un pool de workers, expiration automatique des réservations, arrêt propre.
- Un simulateur de ruée (`cmd/rush`) qui vérifie l'absence de survente.

La note d'architecture est dans [`docs/architecture.md`](docs/architecture.md). La collection Bruno est dans [`bruno/`](bruno/).

## Les règles du jeu

1. **Jamais de survente** : à tout instant, paires réservées + en paiement + payées ≤ stock du drop.
2. **Une paire par acheteur** et par drop : un acheteur ne peut avoir qu'une commande active.
3. **Pas avant l'heure** : une commande sur un drop pas encore ouvert (ou déjà fermé) est refusée.
4. **Expiration** : une réservation non payée dans le délai redevient disponible.
5. **Paiement asynchrone** : `POST /orders/{id}/pay` répond tout de suite `202 Accepted` ; un pool de workers traite le paiement plus tard (délai aléatoire, environ 10 % de refus).

## Installer et lancer

Prérequis : **Go 1.26 ou plus récent** (`go version`). Aucune autre installation : SQLite est embarqué (`modernc.org/sqlite`, écrit en Go, sans CGO), il n'y a ni Docker ni serveur de base de données.

```bash
git clone https://github.com/lowan-qrt/dropzone.git
cd dropzone

# Le secret JWT est obligatoire : il n'a volontairement aucune valeur par défaut.
export JWT_SECRET="un-secret-long-et-aleatoire"

go run ./cmd/api
```

Le serveur écoute sur `http://127.0.0.1:8080` et crée le fichier de base `dropzone.db` au premier lancement (ce fichier est ignoré par Git). Vérification :

```bash
curl http://localhost:8080/health
```

**Arrêt propre** : `Ctrl+C` (ou `SIGTERM`). Le serveur cesse d'accepter des requêtes, termine celles en cours, puis les workers de paiement terminent les paiements déjà reçus, l'expiration s'arrête, et la base se ferme en dernier. Un deuxième `Ctrl+C` force l'arrêt immédiat.

## Variables d'environnement

| Variable | Rôle | Défaut |
|---|---|---|
| `JWT_SECRET` | secret qui signe les jetons JWT. **Obligatoire** : le serveur refuse de démarrer sans lui | — |
| `PORT` | port d'écoute | `8080` |
| `DATABASE_PATH` | chemin du fichier SQLite | `dropzone.db` |
| `PAYMENT_WORKERS` | nombre de workers qui traitent les paiements en parallèle (au moins 1) | `4` |
| `RESERVATION_TTL` | durée de vie d'une réservation non payée, au format Go (`30s`, `2m`) | `30s` |

Aucun secret n'est dans le dépôt : `.env` et `*.db` sont ignorés par Git.

## Endpoints

Toutes les erreurs ont la même forme JSON : `{"error": "Conflict", "message": "drop 3 : épuisé"}`. Les routes protégées attendent l'en-tête `Authorization: Bearer <jeton>`, le jeton étant celui renvoyé par `POST /auth/login`.

Un identifiant illisible dans l'URL (texte, `0`, négatif) donne toujours `404`.

### Authentification et drops (partie A)

| Méthode et route | Qui | Succès | Erreurs |
|---|---|---|---|
| `GET /health` | public | 200 | — |
| `POST /auth/register` | public | 201 | 400, 409 (e-mail déjà pris), 422 |
| `POST /auth/login` | public | 200 `{"token": "..."}` | 400, 401 |
| `GET /drops` | public | 200, tableau de drops du plus récent au plus ancien (`[]` s'il n'y en a aucun) | 500 |
| `GET /drops/{id}` | public | 200, le drop et son `status` | 404 |

**Statut d'un drop.** `GET /drops/{id}` ajoute au drop un champ `status`, **calculé à chaque lecture** et jamais stocké (il deviendrait faux dès que l'heure tourne) :

| `status` | Signification |
|---|---|
| `upcoming` | la vente n'a pas encore commencé |
| `live` | la vente est ouverte et il reste au moins une paire |
| `sold_out` | la vente est ouverte mais toutes les paires sont prises |
| `closed` | l'heure de fermeture est passée (l'instant de fermeture est inclus) |

Les paires restantes se calculent comme dans la note d'architecture : `stock − commandes actives`. Le champ `status` n'apparaît que sur `GET /drops/{id}`, pas dans la liste.

```json
{"id": 1, "product": "Sneaker X", "description": "Edition limitee", "price": 12000, "stock": 3,
 "opens_at": "2020-01-01T00:00:00Z", "closes_at": "2099-01-01T00:00:00Z", "seller_id": 1, "status": "live"}
```

Le prix est en centimes, les dates sont en UTC au format RFC 3339 (`2099-01-01T00:00:00Z`).

**Pas encore disponible** (prévu par le sujet, absent du code actuel : ces routes répondent `405 Method Not Allowed`) :

- `POST /drops` : création d'un drop par un vendeur (201 + `Location`, erreurs 401, 403, 422). La création et sa validation existent dans le service et le repository, mais aucune route n'est branchée.
- `PATCH /drops/{id}` et `DELETE /drops/{id}` : modification et suppression par le vendeur du drop (200 et 204, erreurs 403, 404, 409 si le drop est déjà ouvert).
- La pagination et le filtre de `GET /drops` (`?status=…&page=…&limit=…`) : ces paramètres sont ignorés pour l'instant et la réponse n'est jamais un `400`.
- `GET /me/orders` : la liste paginée de ses commandes, qui attend cette pagination.

En attendant `POST /drops`, un drop se crée directement dans la base (voir l'exemple de session).

### Commandes et concurrence (partie B)

| Méthode et route | Qui | Succès | Erreurs |
|---|---|---|---|
| `POST /drops/{id}/orders` | acheteur | 201, commande `reserved` | 401, 403, 404, 409 (épuisé, pas encore ouvert, vente terminée, déjà une commande active) |
| `GET /orders/{id}` | acheteur de la commande | 200 | 401, 403, 404 |
| `POST /orders/{id}/pay` | acheteur de la commande | **202 Accepted**, commande `payment_pending` | 401, 403, 404, 409 (statut incompatible), 503 (file de paiement saturée, on peut réessayer) |
| `POST /orders/{id}/cancel` | acheteur de la commande | 200, commande `cancelled` | 401, 403, 404, 409 |
| `GET /drops/{id}/stats` | vendeur du drop | 200 | 401, 403, 404 |

Réponse de `GET /drops/{id}/stats` (montants en centimes) :

```json
{"stock": 100, "reserved": 3, "payment_pending": 0, "paid": 94, "remaining": 3, "revenue": 940000}
```

### Cycle de vie d'une commande

```
POST /drops/{id}/orders
        │
    reserved ──── délai dépassé ─────────► expired            (la paire retourne au stock)
        │  └───── POST /orders/{id}/cancel ► cancelled        (la paire retourne au stock)
        │
        └─ POST /orders/{id}/pay
              │
        payment_pending ── paiement accepté ──► paid
              │
              └────────── paiement refusé ────► payment_failed (la paire retourne au stock)
```

## Exemple de session

```bash
# 1. Un vendeur et deux acheteurs
curl -X POST localhost:8080/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"vendeur@test.fr","password":"motdepasse123","role":"seller"}'
curl -X POST localhost:8080/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"alice@test.fr","password":"motdepasse123","role":"buyer"}'

# 2. Un drop de 100 paires, ouvert, appartenant au vendeur.
#    POST /drops n'existe pas encore : on l'insère directement dans la base avec sqlite3
#    (l'outil en ligne de commande de SQLite, installé par défaut sur macOS et la plupart
#    des Linux). Prix en centimes, dates en UTC au format RFC 3339.
sqlite3 dropzone.db "INSERT INTO drops (product, description, price, stock, opens_at, closes_at, seller_id)
  VALUES ('Sneaker X', 'Edition limitee', 12000, 100, '2020-01-01T00:00:00Z', '2099-01-01T00:00:00Z',
          (SELECT id FROM users WHERE email = 'vendeur@test.fr'));"
curl localhost:8080/drops/1        # "status":"live"

# 3. Connexion : le jeton est dans la réponse
curl -X POST localhost:8080/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"alice@test.fr","password":"motdepasse123"}'
# {"token":"eyJ..."}   -> à exporter : export TOKEN=eyJ...

# 4. Réserver une paire du drop 1, puis la payer
curl -X POST localhost:8080/drops/1/orders -H "Authorization: Bearer $TOKEN"
curl -X POST localhost:8080/orders/1/pay    -H "Authorization: Bearer $TOKEN"   # 202 tout de suite

# 5. Relire la commande : le worker a terminé, elle est « paid » (ou « payment_failed »)
curl localhost:8080/orders/1 -H "Authorization: Bearer $TOKEN"
```

La collection [Bruno](bruno/) enchaîne ces appels sans rien recopier : ouvrez le dossier `bruno/` dans [Bruno](https://www.usebruno.com/) (*Open Collection*), choisissez l'environnement `local`, puis lancez le dossier « Commandes et concurrence » (*Run*). Les jetons et les identifiants de commande se remplissent tout seuls. Elle suppose que le drop `dropId` (1 par défaut, modifiable dans l'environnement) existe, appartient à `vendeur@test.fr` et a au moins 2 paires. Pour la rejouer, changez `dropId` : un acheteur dont le paiement a réussi garde sa commande active.

## Lancer le simulateur de ruée (`cmd/rush`)

Le simulateur crée des acheteurs, les lance tous en même temps sur un drop, paie les commandes obtenues, puis lit `GET /drops/{id}/stats` pour **vérifier qu'il n'y a pas de survente**.

```bash
# Le serveur tourne dans un autre terminal (go run ./cmd/api).
go run ./cmd/rush -url http://localhost:8080 -drop 1 -buyers 1000 -workers 200
```

```
Drop 1 avant la ruée : stock 100 · paires occupées 0 · restantes 100
1000 acheteurs créés
Ruée : 1000 commandes envoyées en 59ms
201 Created : 100
409 Conflict : 900
autres : 0
Paiements lancés : 100
Bilan du drop 1 : stock 100 · payées 94 · refusées 6 · restantes 6 · chiffre d'affaires 940000 centimes
Invariant respecté : 94 ≤ 100 ✔
```

**Le drop attaqué doit appartenir au vendeur du simulateur.** Les statistiques sont réservées au vendeur du drop : le drop doit donc appartenir au compte `vendeur-rush@rush.test` (mot de passe `rush-mot-de-passe-123`), ou à votre vendeur, que vous indiquez avec `-seller-email` et `-seller-password`.

Le simulateur n'inscrit ce vendeur qu'au moment où il se lance, or le drop doit déjà exister. Tant que `POST /drops` n'est pas disponible, préparez les deux à la main (le simulateur réutilisera le compte, un `409` à son inscription est normal) :

```bash
curl -X POST localhost:8080/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"vendeur-rush@rush.test","password":"rush-mot-de-passe-123","role":"seller"}'

sqlite3 dropzone.db "INSERT INTO drops (product, description, price, stock, opens_at, closes_at, seller_id)
  VALUES ('Sneaker Rush', 'Test de ruee', 10000, 100, '2020-01-01T00:00:00Z', '2099-01-01T00:00:00Z',
          (SELECT id FROM users WHERE email = 'vendeur-rush@rush.test'));"
```

| Option | Rôle | Défaut |
|---|---|---|
| `-url` | adresse de l'API | `http://localhost:8080` |
| `-drop` | identifiant du drop attaqué (**obligatoire**) | — |
| `-buyers` | nombre d'acheteurs | `1000` |
| `-workers` | nombre maximum de requêtes en même temps | `200` |
| `-scenario` | `rush` (tous les acheteurs) ou `same-buyer` | `rush` |
| `-attempts` | commandes simultanées du même acheteur (scénario `same-buyer`) | `50` |
| `-seller-email`, `-seller-password` | le vendeur du drop | `vendeur-rush@rush.test` |
| `-wait` | attente maximale de la fin des paiements | `1m` |

**Second scénario**, la règle 2 : un même acheteur envoie 50 commandes en même temps, une seule doit réussir.

```bash
go run ./cmd/rush -url http://localhost:8080 -drop 1 -scenario same-buyer -attempts 50
```

| Code de sortie | Signification |
|---|---|
| `0` | tout est correct |
| `1` | **survente détectée** |
| `2` | erreur technique (serveur injoignable, drop inconnu, option invalide) |

Pour que le contrôle ne soit pas faussé, gardez un `RESERVATION_TTL` plus long que la ruée (le défaut de 30 s convient).

## Lancer les tests

```bash
gofmt -l .                  # ne doit rien afficher
go vet ./...                # aucun avertissement
go test -race ./...         # tous les tests, avec le détecteur de courses (data races)
```

Les tests de concurrence (dans `internal/service/order_concurrency_test.go`) :

| Test | Ce qu'il prouve |
|---|---|
| `TestOrderService_Concurrence_500Acheteurs` | 500 goroutines commandent sur 50 paires : **exactement 50** sont acceptées, 450 reçoivent « épuisé » |
| `TestOrderService_Concurrence_MemeAcheteur` | un même acheteur qui commande en même temps n'obtient qu'**une** commande |
| `TestOrderRepository_Concurrence_BaseSeule` | sans le verrou du service, **la base protège à elle seule** le stock |
| `TestOrderService_Cancel_Concurrent` | 20 annulations simultanées de la même commande : une seule réussit |
| `TestOrderService_PayEtCancel_Course` | un paiement et une annulation simultanés : un seul gagne, jamais les deux |

Les tests de `cmd/rush` font tourner le simulateur contre la vraie API, puis contre une fausse API qui survend pour prouver que la survente est détectée.

## Structure du dépôt

```
cmd/api/            point d'entrée du serveur : assemblage des couches, routes, arrêt propre
cmd/rush/           simulateur de ruée
internal/handler/   couche HTTP : lit la requête, appelle le service, choisit le code de statut
internal/service/   règles métier (verrou du stock, propriété des commandes, rôles)
internal/repository/ accès à la base : tout le SQL
internal/model/     structures partagées (Drop, Order, User, statuts)
internal/auth/      hachage bcrypt et jetons JWT
internal/config/    lecture des variables d'environnement
internal/database/  ouverture de SQLite, schéma, réglages des écritures simultanées
internal/worker/    pool de paiement et expiration des réservations
internal/testutil/  base temporaire pour les tests
docs/               note d'architecture
bruno/              collection de requêtes
```

## Dépendances

Seules les dépendances autorisées par le sujet sont utilisées :

| Dépendance | Rôle |
|---|---|
| `modernc.org/sqlite` | pilote SQLite écrit en Go (pas de CGO) |
| `golang.org/x/crypto` | `bcrypt`, hachage des mots de passe |
| `github.com/golang-jwt/jwt/v5` | signature et vérification des jetons JWT |

Les autres lignes de `go.mod` (marquées `// indirect`) sont les dépendances de ces trois bibliothèques.
