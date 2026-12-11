# Note d'architecture

Cette note décrit **les couches** du projet et, surtout, **comment on garantit l'absence de survente**. Les schémas sont en [Mermaid](https://mermaid.js.org/) : GitHub les affiche directement.

## 1. Les couches

Le code suit l'architecture en couches demandée : **handlers HTTP → services → repositories**, reliés par des **interfaces** (des contrats : une liste de méthodes, sans code).

```mermaid
flowchart TD
    C["Client : curl, Bruno, cmd/rush"] --> M["Middleware : RequireAuth puis RequireRole"]
    M --> H["Handler : HTTP uniquement"]
    H --> S["Service : règles métier"]
    S --> R["Repository : tout le SQL"]
    R --> DB[("SQLite")]
    S -- "Submit" --> P["Pool de paiement : N workers"]
    P --> R
    E["Expirer : goroutine de fond"] --> R
```

| Couche | Paquet | Son rôle | Ce qu'elle ne fait **jamais** |
|---|---|---|---|
| Middleware | `internal/handler` | vérifie le jeton JWT et le rôle, range l'identité dans le contexte de la requête | de règle métier |
| Handler | `internal/handler` | lit la requête, appelle le service, choisit le code de statut, écrit le JSON | de SQL, de règle métier |
| Service | `internal/service` | applique les règles : verrou du stock, propriété d'une commande, rôles | de HTTP, de SQL |
| Repository | `internal/repository` | exécute le SQL et traduit les erreurs de la base en erreurs métier | de règle métier, de HTTP |
| Workers | `internal/worker` | paiement en arrière-plan, expiration des réservations | de HTTP |

**Les interfaces sont déclarées du côté de celui qui les utilise** (« côté consommateur ») : le handler définit `OrderService`, le service définit `PaymentQueue`, le pool de paiement définit `OrderPayer`, l'expirer définit `OrderExpirer`. Le vrai objet (SQLite, pool) satisfait le contrat sans le connaître, et les tests y branchent un **faux** : c'est ce qui permet de tester chaque couche seule, sans base de données.

L'assemblage se fait en un seul endroit, `cmd/api/main.go`, du bas vers le haut : configuration → base → repository → service → handler → routes.

## 2. Comment on garantit l'absence de survente

**Le problème.** 500 acheteurs demandent la dernière paire au même instant. Un raisonnement naïf (« je lis combien il en reste, puis j'enregistre ma commande ») est faux : entre la lecture et l'écriture, un autre acheteur peut avoir pris la paire. C'est une **condition de course** (*race condition*) : le résultat dépend de l'ordre d'arrivée des requêtes.

**La solution : une défense en profondeur.** Chaque protection suffit seule pour le stock ; on les empile pour que la sécurité ne dépende jamais d'une seule.

```
 Requête POST /drops/{id}/orders
              │
              ▼
 ┌─ ① VERROU DANS LE CODE : sync.Mutex de OrderService ──────────────────────┐
 │    une seule réservation à la fois dans le programme                      │
 │                                                                           │
 │   ┌─ ② TRANSACTION EN BASE : BEGIN IMMEDIATE ──────────────────────────┐  │
 │   │    une seule transaction d'écriture à la fois dans la base         │  │
 │   │                                                                    │  │
 │   │   1. lire le drop (stock, dates d'ouverture et de fermeture)       │  │
 │   │   2. COMPTER les commandes actives du drop                         │  │
 │   │   3. actives ≥ stock ?  oui → ErrSoldOut (409)                     │  │
 │   │   4. INSERT de la commande                                         │  │
 │   │        └─ ③ INDEX UNIQUE PARTIEL : une commande active par         │  │
 │   │             acheteur et par drop, garanti par la base elle-même    │  │
 │   └────────────────────────────────────────────────────────────────────┘  │
 └───────────────────────────────────────────────────────────────────────────┘
```

### Les protections, une par une

| N° | Protection | Où | Ce qu'elle garantit |
|---|---|---|---|
| ① | `sync.Mutex` | `OrderService.Reserve` (`internal/service/order.go`) | deux réservations ne s'exécutent jamais en même temps dans le programme : « compter puis insérer » n'est jamais coupé en deux |
| ② | Transaction `BEGIN IMMEDIATE` | `database.Open` (`_txlock=immediate`) et `SQLiteOrderRepository.Reserve` | lecture du drop, comptage et insertion forment **un bloc indivisible** ; une transaction prend le droit d'écrire dès son début, donc deux transactions ne peuvent pas compter en même temps |
| ② bis | Une seule connexion + délai d'attente | `db.SetMaxOpenConns(1)`, `busy_timeout(5000)` | SQLite n'accepte qu'un écrivain à la fois : avec une seule connexion, les requêtes passent l'une après l'autre au lieu de se disputer le droit d'écrire ; si la base est occupée, on attend jusqu'à 5 s au lieu d'échouer avec « database is locked » |
| ③ | Index unique **partiel** | `idx_orders_one_active_per_buyer` (`internal/database/database.go`) | un acheteur n'a **qu'une** commande active par drop (règle 2), même si le code était contourné |
| ④ | Stock **calculé**, jamais stocké | `COUNT(*)` des commandes actives | il n'existe aucun compteur de stock à désynchroniser : le stock restant est `stock − commandes actives` |

### Le stock est calculé, pas stocké

La colonne `stock` du drop ne change jamais : c'est le nombre de paires **au départ**. Les paires encore disponibles se déduisent des commandes :

```
restantes = stock − (commandes reserved + payment_pending + paid)
```

Ces trois statuts sont les statuts **actifs** : ils occupent une paire. Les statuts `payment_failed`, `expired` et `cancelled` **rendent la paire** sans qu'on ait rien à remettre à jour : la commande cesse simplement d'être comptée. C'est ce qui rend l'annulation, l'expiration et le refus de paiement impossibles à « oublier ».

L'index unique partiel s'appuie sur la même définition (`WHERE status IN ('reserved', 'payment_pending', 'paid')`) : un acheteur dont la commande a expiré peut donc recommander, parce que l'ancienne commande n'est plus active.

*Pourquoi compter plutôt que `UPDATE drops SET stock = stock - 1 WHERE stock > 0` ?* Le sujet accepte les deux. Compter dans une transaction évite d'avoir à **remettre** une paire à chaque annulation, expiration ou refus de paiement (et d'oublier un cas) : l'état est dérivé, il ne peut pas diverger.

### Le déroulé avec la dernière paire

```mermaid
sequenceDiagram
    participant A as Acheteur A
    participant B as Acheteur B
    participant S as OrderService et son mutex
    participant D as SQLite
    A->>S: Reserve, dernière paire
    B->>S: Reserve, dernière paire
    Note over S: Le verrou laisse passer A, B attend
    S->>D: BEGIN IMMEDIATE pour A
    D-->>S: 0 commande active, stock 1, INSERT, COMMIT
    S-->>A: 201 Created
    Note over S: A libère le verrou, B passe
    S->>D: BEGIN IMMEDIATE pour B
    D-->>S: 1 commande active, stock 1, refus
    S-->>B: 409 Conflict, épuisé
```

### Et si on retire une protection ?

Question probable en soutenance : « Que se passe-t-il si on retire ce mutex ? »

| Si on retire… | Ce qui se passe | Preuve par les tests |
|---|---|---|
| le **mutex** ① | deux réservations se chevauchent dans le service. Le stock reste protégé **par la base** (②), mais on perd la première des deux défenses et les requêtes s'empilent sur la connexion | `TestOrderService_Reserve_Verrou` **échoue** (un faux repository lent détecte le chevauchement) ; `TestOrderRepository_Concurrence_BaseSeule` **réussit** : la base, seule, laisse passer exactement 50 commandes sur 500 |
| la **transaction immédiate** ② / la connexion unique | des réservations échouent avec « database is locked » (erreurs, pas de survente) | `TestOrderRepository_Concurrence_BaseSeule` échoue tant que `database.Open` n'est pas réglé |
| l'**index unique** ③ | un même acheteur peut obtenir plusieurs paires en envoyant ses requêtes en même temps (règle 2 violée) : c'est le seul endroit où la règle est imposée | `TestOrderService_Concurrence_MemeAcheteur` échouerait |
| le **calcul du stock** ④ | sans comptage, plus rien ne limite le nombre de commandes | `TestOrderService_Concurrence_500Acheteurs` échouerait |

### Les preuves

| Test | Ce qu'il prouve |
|---|---|
| `TestOrderService_Concurrence_500Acheteurs` | 500 goroutines, 50 paires : **exactement 50** acceptées, 450 « épuisé », et le comptage direct en base confirme |
| `TestOrderRepository_Concurrence_BaseSeule` | même résultat **sans** le verrou du service : la base protège à elle seule |
| `TestOrderService_Concurrence_MemeAcheteur` | un acheteur qui envoie ses commandes en même temps n'en obtient qu'une |
| `cmd/rush` | la même chose contre le vrai serveur HTTP, avec 1000 acheteurs, et un code de sortie `1` en cas de survente |

Tous ces tests s'exécutent avec `go test -race ./...` : le détecteur de courses (*race detector*) signale tout accès concurrent non protégé à une même donnée.

## 3. Les changements de statut sans course

Un paiement, une annulation et l'expiration peuvent viser **la même commande au même instant**. Aucune ne fait « lire le statut, puis écrire » (la lecture serait périmée au moment d'écrire). Chacune fait **une seule requête conditionnelle** :

```sql
UPDATE orders SET status = 'cancelled' WHERE id = ? AND status = 'reserved'
```

Puis `RowsAffected()` : **1 ligne modifiée** = on a gagné ; **0** = quelqu'un a changé le statut avant nous, le service répond `409`. SQLite n'exécute qu'une écriture à la fois : un seul des appels simultanés peut voir `status = 'reserved'`.

```mermaid
stateDiagram-v2
    [*] --> reserved : POST drops id orders
    reserved --> payment_pending : pay
    reserved --> cancelled : cancel
    reserved --> expired : délai dépassé
    payment_pending --> paid : paiement accepté
    payment_pending --> payment_failed : paiement refusé
    paid --> [*]
```

Seule `Reserve` prend le verrou : `Cancel` et `Pay` ne **créent** aucune commande, elles ne peuvent donc jamais provoquer de survente. Preuves : `TestOrderService_Cancel_Concurrent` (20 annulations simultanées, une seule réussit) et `TestOrderService_PayEtCancel_Course` (un paiement et une annulation lancés ensemble sur 30 commandes : un seul gagne à chaque fois).

## 4. Paiement asynchrone, expiration, arrêt propre

**Paiement (règle 5).** `POST /orders/{id}/pay` passe la commande de `reserved` à `payment_pending`, la met dans un **channel** (une file d'attente entre goroutines) et répond `202 Accepted` tout de suite. `PAYMENT_WORKERS` goroutines lisent ce channel, simulent le paiement (délai aléatoire, environ 10 % de refus) et passent la commande à `paid` (avec sa date) ou `payment_failed`.

- *Pourquoi un channel ?* Il découple la requête HTTP (qui doit répondre vite) du traitement lent, et limite le nombre de paiements en parallèle au nombre de workers.
- *Avec ou sans tampon ?* Avec : 100 places. Sans tampon, chaque `Submit` attendrait qu'un worker soit libre, et la réponse ne serait plus immédiate.
- *Si le tampon est plein ?* `Submit` ne bloque jamais : il refuse, le service remet la commande à `reserved` et l'API répond `503`. L'acheteur peut réessayer. Sans ce retour en arrière, la commande resterait en `payment_pending` pour toujours.

**Expiration (règle 4).** Une goroutine de fond (`worker.Expirer`) se réveille chaque seconde (un *ticker*) et passe à `expired` les réservations plus anciennes que `RESERVATION_TTL`, avec la même requête conditionnelle (`WHERE status = 'reserved' AND reserved_at < ?`). Une commande déjà `payment_pending` ou `paid` n'expire jamais.

**Arrêt propre.** Sur `Ctrl+C` ou `SIGTERM` (`signal.NotifyContext`), `main` exécute la séquence suivante, **dans cet ordre** :

1. `http.Server.Shutdown` : le serveur n'accepte plus de requêtes et termine celles en cours (10 s au plus) ;
2. `PaymentPool.Stop()` : le channel est fermé, les workers **terminent les paiements déjà reçus**, puis `Stop` rend la main ;
3. l'expirer s'arrête avec le contexte annulé ;
4. la base se ferme en tout dernier.

L'ordre compte : le serveur s'arrête avant le pool, car ses requêtes en cours peuvent encore mettre un paiement dans la file ; la base se ferme après tout le monde, sinon les workers n'auraient plus où écrire. Le pool est démarré avec `context.Background()` et non avec le contexte du signal : un contexte annulé empêcherait les paiements en cours d'écrire leur résultat. **Réponse à « que devient un paiement en cours si on arrête le serveur ? » : il va à son terme.**

## 5. Sécurité

- **Mots de passe** : hachés avec **bcrypt** (`bcrypt.DefaultCost`, lent exprès pour gêner les attaques par essais). Le hash n'apparaît jamais dans une réponse JSON (`json:"-"`). Une erreur de connexion est la même pour un e-mail inconnu et un mot de passe faux : `401 identifiants incorrects`.
- **Jetons JWT** : signés en HS256 avec `JWT_SECRET`, valables 24 h ; la vérification n'accepte que cet algorithme. Le jeton porte l'identifiant et le rôle de l'utilisateur.
- **Rôles** : deux middlewares empilés. `RequireAuth` (jeton valide, sinon `401`) puis `RequireRole` (bon rôle, sinon `403`) ; le handler ne s'exécute qu'ensuite. L'identité vient **toujours du jeton**, jamais du corps de la requête.
- **Propriété des ressources** : une commande n'est lisible, payable et annulable que par son acheteur (`403` pour un autre) ; les statistiques d'un drop ne sont lisibles que par son vendeur. Le service lit d'abord (`404`) puis compare le propriétaire (`403`), et ne renvoie aucune donnée en cas de refus.
- **Aucun secret dans le dépôt** : `JWT_SECRET` est obligatoire et n'a pas de valeur par défaut (le serveur refuse de démarrer sans lui) ; `.env` et `*.db` sont ignorés par Git.
- **Erreurs** : une erreur technique renvoie un message générique (`erreur interne du serveur`) ; le détail (SQL, chemins) reste dans les journaux du serveur.

## 6. Limites connues

- **Un seul verrou pour tous les drops** : deux drops différents se réservent l'un après l'autre. C'est correct (jamais de survente) mais pas optimal ; on pourrait prendre un verrou par drop.
- **Le verrou ① ne protège qu'un seul programme.** Avec plusieurs instances du serveur, seules la transaction ② et l'index ③ protègent : c'est pour cela qu'elles existent.
- **SQLite n'accepte qu'un écrivain à la fois.** C'est ce qui rend les protections ② simples, et c'est la limite de débit : avec PostgreSQL, on remplacerait `BEGIN IMMEDIATE` par un verrou de ligne (`SELECT ... FOR UPDATE`).
- **Un plantage du serveur pendant un paiement** laisse la commande en `payment_pending` : l'arrêt propre évite ce cas, un plantage brutal non. La corriger demanderait un « rattrapage » des commandes bloquées au redémarrage.
