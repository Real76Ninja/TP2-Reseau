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

*(Sections à compléter : lancement dans le cluster, création des Secrets,
coups possibles et fins de partie, taille de l'image, HPA, test de la NetworkPolicy.)*
