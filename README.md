# TP2 — Jeu d'échecs en réseau

Serveur Go (UDP 8081 + API HTTPS), client Go (pont WebSocket local), interface Avalonia, déploiement Kubernetes.
L'énoncé complet est dans [2.md](2.md).

## Structure

| Dossier | Contenu |
| --- | --- |
| `cmd/serveur` | Serveur : API HTTP, sessions UDP, jeu (Stockfish), relais entre pods |
| `cmd/client` | Client : API HTTPS, session UDP, WebSocket locale pour l'interface |
| `cmd/charge` | Générateur de charge (HPA) |
| `internal/protocole` | Format TLV des messages UDP, codec chiffré, validation ; partagé client/serveur |
| `internal/chiffrement` | X25519, signature ECDSA, dérivation des clés, AES-256-GCM, HMAC-SHA256 |
| `internal/serveur/…` | `api` (HTTP, JWT, limites), `jetons`, `udp` (sessions), `jeu` (parties), `regles` (fins de partie), `stockfish` (UCI), `relais` (entre pods), `bd` (MariaDB), `config` |
| `internal/client/…` | `api` (HTTPS), `session` (UDP), `pont` (traduction JSON ↔ UDP), `ws` (WebSocket locale), `config` |
| `interface/` | Projet Avalonia (`EchecsInterface`) et ses tests (`EchecsInterface.Tests`) |
| `k8s/`, `Dockerfile` | Déploiement |
| `scripts/` | Scripts PowerShell (clés, base de dev, serveur de dev, cluster, Secrets, tests) |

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

### Jouer en développement : deux clients et deux interfaces

```powershell
go build -o bin\client.exe .\cmd\client
```

```powershell
powershell -ExecutionPolicy Bypass -File scripts\dev-config-client.ps1
```

```powershell
bin\client.exe dev\client-a.json
```

```powershell
dotnet run --project interface\EchecsInterface -- dev\client-a.json
```

`dev-config-client.ps1` écrit `dev/client-a.json` et `dev/client-b.json` (WebSocket 9101 et 9102,
fichiers de jeton et noms d'utilisateur distincts) ; refaire les deux dernières commandes avec
`client-b.json` pour le second joueur. Avec `-Cluster`, il écrit les variantes `*-cluster.json`
(UDP 8081, HTTPS 443).

### Configuration du client

Le chemin du fichier JSON se passe en argument au client (`client.exemple.json` en donne la forme) :

| Champ | Rôle |
| --- | --- |
| `serveur`, `port_udp`, `port_https` | adresse du serveur (`127.0.0.1`, 8081 et 443 dans le cluster) |
| `cle_publique_serveur` | clé publique ECDSA (PEM) qui vérifie la signature de la poignée de main |
| `certificat_gateway` | certificat auto-signé (PEM) de la Gateway, seule racine acceptée pour le TLS |
| `port_websocket`, `fichier_jeton`, `origines_autorisees` | WebSocket locale (`127.0.0.1` seulement), fichier du jeton local (0600, relatif au fichier de configuration), origines acceptées si un en-tête `Origin` est présent |
| `utilisateur` | nom d'utilisateur, enregistré par le client après l'inscription |

## Protocole UDP et chiffrement

* **Format** : `[type 1][longueur 2, gros-boutiste][contenu][hachage 32]`, 1400 octets au plus ; le
  contenu est une suite d'étiquettes (TLV) triées. Les `Hello` circulent en clair avec un SHA-256 ;
  les autres messages portent `nonce 12 ‖ AES-256-GCM(contenu)` et un HMAC-SHA256 sur l'en-tête et
  le contenu, vérifié (`hmac.Equal`) **avant** le déchiffrement.
* **Poignée de main** : clés éphémères X25519 ; le serveur signe `SHA-256(pubClient ‖ pubServeur)`
  avec sa clé ECDSA P-256, que le client vérifie avec la clé publique de sa configuration.
  Clés de session : `SHA-256(secret ‖ "enc")` et `SHA-256(secret ‖ "mac")`.
* **Séquence** : chaque requête porte un numéro croissant. Le client renvoie après 1 s (même numéro,
  nouveau nonce) et considère la session perdue après 3 essais ; le serveur qui reçoit de nouveau le
  dernier numéro renvoie sa dernière réponse sans retraiter la requête.
* **Rejet silencieux** (journalisé) : taille, hachage, HMAC, déchiffrement, sens du type, champ
  obligatoire manquant, numéro déjà vu, adresse sans session.
* **Ping** toutes les 5 s ; le `Pong` donne les demi-coups joués, ce qui permet au client de se
  resynchroniser (action 7). Une session sans message pendant 30 s est fermée et sa partie suspendue.

## Interface Avalonia

![Partie contre Stockfish](docs/interface.png)

Interface **mince** (`interface/EchecsInterface`, .NET 10, Avalonia 12, MVVM avec CommunityToolkit.Mvvm) :
elle ne parle qu'à la WebSocket du client Go (`System.Net.WebSockets.ClientWebSocket`) et ne contient
aucune règle du jeu. Elle reçoit en argument le fichier de configuration du client, où elle lit le
port de la WebSocket et le fichier de jeton local (premier message envoyé).

```powershell
dotnet run --project interface\EchecsInterface -- dev\client-a.json
```

* inscription (mot de passe seulement, puis affichage du nom généré) et connexion ;
* état de la connexion avec le serveur ; une interface rouverte alors que le client a toujours sa
  session arrive directement au jeu, et le client lui renvoie la partie en cours (« etat ») ;
* liste des joueurs connectés avec « Inviter », invitations reçues (Accepter / Refuser) ;
* plateau construit depuis la FEN reçue, tour et état de la partie, adversaire, historique des coups ;
* clic sur une pièce : coups possibles demandés au serveur (action 1) et marqués ; clic sur la case
  d'arrivée : coup envoyé et montré tout de suite, **remis à sa case de départ** si le serveur le refuse ;
* promotion : fenêtre modale qui demande la pièce (dame, tour, fou, cavalier), ajoutée au coup (`e7e8q`) ;
* menu Statut : actif ↔ inactif (inactif sauvegarde la partie en cours) ;
* proposer la nulle (et accepter / refuser celle de l'adversaire), abandonner, sauvegarder ;
* parties sauvegardées avec « Reprendre », désactivé quand l'adversaire n'est pas connecté.

L'interface se fie au `code` des `resultat`, jamais au texte de `message`.

Types WebSocket ajoutés à ceux de l'énoncé (du client vers l'interface) : `invitation_refusee`
(événement 2 : invitation refusée ou expirée) et `nulle_refusee` (événement 6). La demande `etat`
reçoit en réponse un `debut` complété de `etat`, `demi_coups` et `dernier_coup`, suivi de `fin` ou
`suspendue` s'il y a lieu.

**Tests** (`interface/EchecsInterface.Tests`, Avalonia Headless et xunit v3 : la vraie fenêtre est
rendue sans écran) : construction depuis la FEN, orientation pour les noirs, coup refusé remis en
place, fenêtre de promotion, numérotation de l'historique, invitations, fin de partie.

```powershell
dotnet run --project interface\EchecsInterface.Tests
```

Avec `ECHECS_CONFIG_CLIENT` (configuration d'un client lancé) et `ECHECS_MDP`, un essai de plus joue
une vraie partie contre Stockfish par le client Go (`ECHECS_INSCRIRE=1` crée d'abord le compte,
`ECHECS_CAPTURES` enregistre des captures).

## Déploiement dans le cluster (Kubernetes de Docker Desktop)

Tout se déploie sans rien compiler à la main : l'image se construit avec le `Dockerfile` et les
manifestes sont dans `k8s/` (espace de noms `echecs`).

```powershell
powershell -ExecutionPolicy Bypass -File scripts\installer-cluster.ps1
```

```powershell
powershell -ExecutionPolicy Bypass -File scripts\generer-cles.ps1
```

```powershell
powershell -ExecutionPolicy Bypass -File scripts\creer-secrets.ps1
```

```powershell
powershell -ExecutionPolicy Bypass -File scripts\deployer.ps1
```

1. `installer-cluster.ps1` : metrics-server v0.9.1 (avec `--kubelet-insecure-tls`, nécessaire sur un
   cluster local dont les kubelets ont des certificats auto-signés) et Envoy Gateway v1.10.0.
2. `generer-cles.ps1` : clés et secrets dans `dev/` (voir plus haut).
3. `creer-secrets.ps1` : les Secrets (voir ci-dessous).
4. `deployer.ps1` : `docker build -t tp2echecs/serveur:1.0.0 .`, puis `kubectl apply -f k8s`,
   attente de la base et du serveur.

Le client se connecte ensuite à `127.0.0.1` : UDP 8081 (Service `LoadBalancer`) et HTTPS 443
(Gateway). `scripts\dev-config-client.ps1 -Cluster` écrit les configurations `dev/client-a-cluster.json`
et `dev/client-b-cluster.json` :

```powershell
bin\client.exe dev\client-a-cluster.json
```

### Secrets

Aucun secret ne figure dans un manifeste commité. `scripts\creer-secrets.ps1` exécute :

```powershell
kubectl -n echecs create secret generic serveur-secrets --from-env-file=dev\secrets.env
kubectl -n echecs create secret generic serveur-cle --from-file=serveur.key=dev\serveur.key
kubectl -n echecs create secret tls gateway-tls --cert=dev\gateway.crt --key=dev\gateway.key
```

| Secret | Contenu | Utilisation |
| --- | --- | --- |
| `serveur-secrets` | `JWT_SECRET`, `JWT_REFRESH_SECRET`, `RELAIS_SECRET`, `DB_PASSWORD` | variables d'environnement du serveur ; `DB_PASSWORD` aussi pour MariaDB |
| `serveur-cle` | clé privée ECDSA P-256 (la même dans tous les pods) | fichier monté en lecture seule (`/secrets/cle`, mode 0440) |
| `gateway-tls` | certificat auto-signé (SAN `127.0.0.1`) et sa clé | terminaison TLS de la Gateway |

### Manifestes

| Fichier | Contenu |
| --- | --- |
| `00-namespace.yaml` | espace de noms `echecs` |
| `10-configmap.yaml` | ports, durées (partie 10 min, invitation 2 min, session 30 s), origines autorisées, adresse de la base, chemins |
| `20-bd.yaml` | MariaDB 11.4.14 : `StatefulSet` d'un pod, Service headless `bd`, volume persistant de 1 Gi, sondes `healthcheck.sh` |
| `30-serveur.yaml` | `Deployment` sans `replicas`, `requests`/`limits`, `readinessProbe` `/readyz`, `livenessProbe` `/healthz` ; Services `serveur-udp` (`LoadBalancer`, UDP 8081 seulement, sans `sessionAffinity`), `serveur-interne` (headless, UDP 9000) et `serveur-api` (`ClusterIP` 8080) |
| `40-gateway.yaml` | `GatewayClass` Envoy, `Gateway` (HTTPS 443 sans `hostname`, TLS terminé avec `gateway-tls`), `HTTPRoute` vers `serveur-api:8080` |
| `50-hpa.yaml` | HPA (voir ci-dessous) |
| `60-networkpolicy.yaml` | NetworkPolicy (voir ci-dessous) |

Le conteneur du serveur tourne en utilisateur 65532 (`runAsNonRoot`), système de fichiers en lecture
seule, sans privilèges (`capabilities: drop ALL`, `allowPrivilegeEscalation: false`), sans jeton de
compte de service. Deux pods qui démarrent ensemble créent les tables avec `CREATE TABLE IF NOT EXISTS` :
l'opération peut se faire deux fois sans erreur.

### Image

`Dockerfile` en trois étapes : compilation du serveur (`golang:1.27.0-alpine3.23`, binaire statique),
compilation de **Stockfish 19** depuis ses sources (`alpine:3.23`, binaire statique,
`ARCH=x86-64-sse41-popcnt` pour tourner sur tout processeur x86-64 récent), puis image d'exécution
`gcr.io/distroless/static-debian12:nonroot`, épinglée par empreinte : ni shell, ni gestionnaire de
paquets, ni secret (le `.dockerignore` exclut `dev/`, les clés et les `.env`).

| Couche | Taille |
| --- | --- |
| Stockfish 19 (réseaux NNUE intégrés au binaire) | 101 Mo |
| Serveur Go (`-trimpath -ldflags="-s -w"`) | 8,8 Mo |
| Base distroless | environ 2 Mo |
| **Image** | **environ 112 Mo décompressée, 84 Mo compressée** |

Presque toute la taille vient des réseaux de neurones de Stockfish, indispensables à son évaluation.

### HPA : justification

* **Minimum 2** : exigé, et le relais n'a d'intérêt qu'à plusieurs pods ; la perte d'un pod ne coupe
  pas le service.
* **Maximum 6** : le cluster local n'a qu'un nœud ; au-delà, les pods se disputent les mêmes cœurs
  et la base devient le goulot.
* **Cible 60 % du CPU demandé (200m)** : la charge vient presque toute de Stockfish (500 ms de calcul
  par coup, un processus par pod, appels sérialisés). Une cible basse ajoute des pods avant que la
  file d'attente devant Stockfish ne dépasse les renvois du client (1 s, trois essais).
* `behavior` : montée rapide (2 pods toutes les 30 s, sans fenêtre de stabilisation), descente
  prudente (fenêtre de 2 minutes, puis 1 pod par minute) pour ne pas retirer un pod à chaque creux.

Un pod qu'on ajoute ne reçoit que de **nouveaux** flux UDP : le Service garde un client sur son pod
tant que son socket reste actif. Les clients d'un pod saturé perdent leur session (aucune réponse
après trois renvois), en rouvrent une sur un nouveau socket, que le Service peut envoyer sur un autre
pod, et reprennent leur partie (action 7).

### Génération de charge

`cmd/charge` ouvre N sessions (API HTTPS puis poignée de main UDP) et joue sans arrêt des parties en
solitaire contre Stockfish au niveau expert. Il choisit ses coups parmi les coups possibles renvoyés
par le serveur (action 1) et ne connaît pas les règles. Il reprend sa partie après une session perdue.
Les comptes sont gardés dans `dev/charge-comptes.json` : l'API limite les inscriptions à 20 par heure
et par adresse.

```powershell
go build -o bin\charge.exe .\cmd\charge
```

```powershell
bin\charge.exe -config dev\client-a-cluster.json -sessions 20 -duree 4m
```

Résultat observé (20 sessions) :

| Heure | CPU moyen (cible 60 %) | Pods | Charge |
| --- | --- | --- | --- |
| 14:08:49 | 0 % | 2 | démarrage, 15 sessions |
| 14:09:10 | 360 % | 2 | 16 sessions, 76 coups |
| 14:09:30 | 497 % | **4** | 17 sessions, 229 coups |
| 14:09:50 | 499 % | **6** | 17 sessions, 426 coups (environ 10 coups/s) |

Après la charge, le HPA retire un pod par minute une fois la fenêtre de 2 minutes passée :
6 → 5 → 4 → 3 → 2 en environ 5 minutes (relevé d'un premier essai : 14:03 fin de la charge, 14:08:21 retour à 2 pods).

```powershell
kubectl -n echecs get hpa serveur -w
```

### NetworkPolicy et son test

`60-networkpolicy.yaml` : la base (TCP 3306) et le relais (UDP 9000) n'acceptent que les pods
étiquetés `app=serveur` ; l'UDP 8081 (clients) et l'API 8080 (Envoy, sondes) restent ouverts.

Le réseau du cluster de Docker Desktop (kindnet) applique bien les NetworkPolicy. Pour le vérifier :

```powershell
powershell -ExecutionPolicy Bypass -File scripts\tester-networkpolicy.ps1
```

Le script lance deux pods `busybox` qui attendent 5 s avant d'envoyer, le temps que kindnet prenne
en compte le pod neuf :

| Depuis | Vers | Attendu | Observé |
| --- | --- | --- | --- |
| pod sans étiquette | `bd:3306` (TCP) | refusé | `nc: bd (10.244.0.13:3306): Connection timed out` |
| pod sans étiquette | pod serveur, UDP 9000 | refusé | rien dans le journal du serveur |
| pod sans étiquette | pod serveur, UDP 8081 (témoin) | accepté | `message rejeté … raison="aucune session pour cette adresse"` |
| pod étiqueté `app=serveur` | `bd:3306` | accepté | `bd (10.244.0.13:3306) open` |
| pod étiqueté `app=serveur` | pod serveur, UDP 9000 | accepté | `relais : message rejeté … erreur="relais : HMAC invalide"` |

Contre-épreuve : sans la politique `serveur-entrees`, le datagramme du pod sans étiquette atteint le
relais (`HMAC invalide` dans le journal), ce qui montre que c'est bien la politique qui le bloquait.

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

## Tests

```powershell
go test ./...
```

```powershell
dotnet run --project interface\EchecsInterface.Tests
```

| Paquet | Ce qui est vérifié |
| --- | --- |
| `protocole` | **jeu d'essai** de l'énoncé (HelloRequest de 70 octets), hachage corrompu, aller-retour chiffré, nouveau nonce au renvoi, **HMAC vérifié avant le déchiffrement**, sens, tailles, champs obligatoires |
| `chiffrement` | échange X25519, dérivation imposée, **signature** de la poignée de main, clés OpenSSL, AES-GCM, HMAC |
| `serveur/udp` | poignée de main et signature vérifiée par le client, **séquence et renvois** (serveur et client, avec un mandataire qui perd des datagrammes), rejets silencieux, événements, statut, session remplacée, fermeture après 30 s |
| `serveur/api`, `serveur/jetons` | **middleware JWT**, algorithme imposé, expiration, révocation (logout), refresh, limites et délais, sondes |
| `serveur/regles` | **matériel insuffisant** (chaque ligne du tableau), évaluation des fins de partie |
| `serveur/stockfish`, `serveur/jeu` | coups légaux, échec, coup de Stockfish ; parties complètes sur MariaDB et Stockfish réels : solitaire, mat du sot, nulle, répétition, suspension et reprise, invitations et expirations |
| `serveur/relais` | HMAC, horodatage, rejeu, deux relais qui échangent dans l'ordre |
| `client/ws` | jeton local (1008 sinon), `Origin`, écoute sur `127.0.0.1` seulement, ping, fichier 0600 |
| `interface` | voir la section Interface Avalonia |

Les tests de `jeu` et `stockfish` ont besoin de MariaDB (`scripts\dev-bd.ps1`) et de Stockfish ; sans
eux, ils sont sautés. `go test -race ./...` passe aussi.
