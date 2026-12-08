# TP2 — Jeu d'échecs en réseau

Serveur Go (UDP 8081 + API HTTPS), client Go (pont WebSocket local), interface Avalonia, déploiement Kubernetes.
L'énoncé complet est dans [2.md](2.md).

## Structure

| Dossier | Contenu |
| --- | --- |
| `cmd/serveur` | Serveur : API HTTP, sessions UDP, jeu (Stockfish), relais entre pods |
| `cmd/client` | Client : API HTTPS, session UDP, WebSocket locale pour l'interface |
| `cmd/charge` | Générateur de charge (HPA) |
| `internal/protocole` | Format TLV des messages UDP, partagé client/serveur |
| `internal/chiffrement` | X25519, ECDSA, dérivation des clés, AES-GCM, HMAC |
| `interface/` | Projet Avalonia (C#) |
| `k8s/` | Manifestes Kubernetes |
| `scripts/` | Scripts utilitaires |

## Clés et secrets de développement

Rien de secret n'est commité. Pour générer les clés de développement dans `dev/` (ignoré par Git) :

```powershell
powershell -ExecutionPolicy Bypass -File scripts\generer-cles.ps1
```

Le script produit la paire ECDSA P-256 du serveur (`serveur.key` en PKCS#8, `serveur.pub` en PKIX),
le certificat auto-signé de la Gateway (`gateway.crt`, `127.0.0.1` dans le SAN) et `secrets.env`
(`JWT_SECRET`, `JWT_REFRESH_SECRET`, `RELAIS_SECRET`, `DB_PASSWORD`, 32 octets aléatoires chacun).

## Lancer en développement (hors du cluster)

```powershell
powershell -ExecutionPolicy Bypass -File scripts\dev-bd.ps1
```

```powershell
powershell -ExecutionPolicy Bypass -File scripts\dev-serveur.ps1
```

`dev-bd.ps1` démarre MariaDB 11.4 dans Docker (`127.0.0.1:3306`, volume `echecs-bd-donnees` ;
`-Supprimer` efface tout). `dev-serveur.ps1` charge `dev/secrets.env` et lance le serveur avec l'API
en **HTTPS (TLS 1.3 minimal)** sur `https://127.0.0.1:8443` (certificat `dev/gateway.crt`) et l'UDP
sur le port 8082 : des ports différents du cluster (443 et 8081), pour faire tourner les deux à la fois.
Dans le cluster, la même image sert l'API en HTTP sur 8080 derrière la Gateway (`API_TLS=false`).

Le serveur lit sa configuration dans l'environnement (ConfigMap et Secrets dans le cluster) et
**refuse de démarrer** si `JWT_SECRET`, `JWT_REFRESH_SECRET` ou `RELAIS_SECRET` est absent ou fait
moins de 32 octets, ou si les deux clés JWT sont identiques.

## API HTTP : choix de sécurité

* **Mots de passe** : bcrypt, coût 12, sel automatique ; jamais journalisés. 10 caractères minimum,
  72 octets UTF-8 maximum.
* **JWT** HS256, algorithme imposé à la validation (`WithValidMethods`), `exp` obligatoire.
  Claims : `sub`, `iat`, `exp`, `jti`, plus `sid` (identifiant de la connexion, commun à l'access
  token et au refresh token). Access token et refresh token signés avec deux clés différentes.
* **`/logout`** révoque le `jti` de l'access token **et** le `sid`, donc aussi le refresh token issu
  du même `/login`. La table `revocations` est en base : la révocation vaut pour tous les pods.
* **`/login`** : 401 « identifiants invalides » dans tous les cas ; un nom inconnu compare quand même
  un hachage bcrypt factice (même temps de réponse). Délai croissant par nom (à partir de 3 échecs)
  et par adresse (à partir de 10) : 1 s, 2 s, 4 s… jusqu'à 15 min, réponse 429 avec `Retry-After`.
  Compteurs en base, partagés par les pods ; remis à zéro après une heure sans échec.
* **`GET /joueurs`** : 30 appels par minute par joueur (`sub` du jeton, pour qu'un `/refresh` ne
  remette pas le compteur à zéro) et par adresse. `/inscription` : 20 par heure par adresse.
* **Adresse du client** : derrière la Gateway (`CONFIANCE_PROXY=true`), dernière entrée de
  `X-Forwarded-For`, celle qu'ajoute Envoy ; hors du cluster, l'en-tête est ignoré.
* **Entrées** : requêtes SQL paramétrées ; corps limité à 4 Kio (`http.MaxBytesReader`),
  `Content-Type: application/json` exigé, champs inconnus refusés ; délais `ReadHeaderTimeout`,
  `ReadTimeout`, `WriteTimeout`, `IdleTimeout`.
* **Schéma** : `CREATE TABLE IF NOT EXISTS` au démarrage, sans erreur si deux pods démarrent ensemble.

## Relais entre pods (UDP 9000)

Chaque pod ne détient que ses propres sessions. Pour livrer un événement (invitation, début, coup,
nulle, fin, suspension) à un joueur, le pod essaie d'abord sa session locale ; sinon il envoie un
datagramme de relais à **tous** les pods, trouvés par `net.LookupIP("serveur-interne")` (Service
headless). Celui qui détient la session chiffre l'événement avec les clés du joueur et le livre ;
les autres l'ignorent (`internal/serveur/relais`).

Format (libre, entre nos pods seulement) :
`version | genre | horodatage (ms) | nonce 8 | instance 8 | UUID du joueur | type | champs | HMAC-SHA256`.

* HMAC-SHA256 avec `RELAIS_SECRET` sur tout le datagramme, vérifié (`hmac.Equal`) avant toute lecture.
* Horodatage : rejet au-delà de 10 secondes d'écart (dans le passé comme dans le futur).
* Nonce retenu pendant la fenêtre : un datagramme rejoué est rejeté.
* Un seul expéditeur par pod (file) : les événements d'un joueur arrivent dans l'ordre (le coup avant la fin).
* Genre 2 : « nouvelle session ici ». Le pod qui détient l'ancienne session du joueur la ferme ; le
  pod émetteur reconnaît sa propre annonce à son identifiant d'instance et l'ignore.
* Datagramme perdu : le `Pong` (demi-coups joués) et l'action 7 resynchronisent le client depuis la base.

**Essai à deux serveurs hors cluster** (même base, ports différents) :

```powershell
scripts\dev-serveur.ps1 -Pod pod-1 -PortRelais 9001 -Relais '127.0.0.1:9001,127.0.0.1:9002'
scripts\dev-serveur.ps1 -Pod pod-2 -PortApi 8444 -PortUdp 8083 -PortRelais 9002 -Relais '127.0.0.1:9001,127.0.0.1:9002'
```

Hors cluster, `HOTE_RELAIS` accepte une liste `hote:port` à la place du nom DNS ; `aucun` désactive
le relais (un seul serveur, valeur par défaut du script).

## Règles du jeu avec Stockfish

Un processus Stockfish par pod (`internal/serveur/stockfish`), piloté en UCI par `os/exec` ; un
mutex garantit qu'une seule suite commande-réponse se déroule à la fois. Les lignes inattendues
(`info string`, `info depth`, lignes vides) sont ignorées ; si Stockfish ne répond plus en 10 s, il
est relancé.

* **Coups possibles** : `position fen <FEN>` puis `go perft 1` ; chaque ligne `e2e4: 1` donne un
  coup légal, jusqu'à `Nodes searched:`. Pour l'action 1, le serveur ne garde que les coups qui
  partent de la case demandée (les deux premiers caractères du coup UCI).
* **Validation d'un coup** : format UCI vérifié, puis le coup doit faire partie des coups légaux.
* **Nouvelle position et échec** : `position fen <FEN> moves <coup>` puis `d` ; la ligne `Fen:` donne
  la nouvelle position, la ligne `Checkers:` (non vide) indique que le camp au trait est en échec.
* **Coup de Stockfish** : `setoption name Skill Level value N` (0, 5, 10, 20 selon le niveau 0 à 3,
  réglé avant chaque `go`), `isready`, puis `go movetime 500` et la ligne `bestmove` (le `ponder`
  est ignoré). Le niveau est enregistré avec la partie.

**Détection des fins de partie** (`internal/serveur/regles`), après chaque coup, pour le camp au trait :

| Fin | Méthode |
| --- | --- |
| Mat | `go perft 1` ne donne aucun coup (`Nodes searched: 0`) et `Checkers:` n'est pas vide |
| Pat | aucun coup légal, `Checkers:` vide |
| 50 coups | 5ᵉ champ de la FEN (compteur de demi-coups) ≥ 100 |
| Répétition | la clé de la position (4 premiers champs de la FEN : pièces, trait, roques, prise en passant) paraît pour la 3ᵉ fois ; les clés de toutes les positions de la partie sont en base |
| Matériel insuffisant | codé dans le serveur à partir des pièces de la FEN : aucune pièce, un seul fou, un seul cavalier, ou un fou de chaque côté sur des cases de même couleur (case foncée quand colonne + rangée est paire) |

Le mat a priorité sur la règle des 50 coups. Les nulles par 50 coups et par répétition sont appliquées
automatiquement (simplification de l'énoncé).

*(Sections à compléter : lancement dans le cluster, création des Secrets,
coups possibles et fins de partie, taille de l'image, HPA, test de la NetworkPolicy.)*
