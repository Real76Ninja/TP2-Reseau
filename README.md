# TP2 — Jeu d'échecs en réseau

| Dossier | Contenu |
| --- | --- |
| `cmd/serveur`, `internal/serveur` | Serveur Go |
| `cmd/client`, `internal/client` | Client Go |
| `cmd/charge` | Programme de génération de charge |
| `interface/` | Projet Avalonia |
| `Dockerfile`, `k8s/` | Déploiement |
| `scripts/` | Scripts PowerShell (clés, Secrets, lancement) |

## Lancer en développement

```powershell
powershell -ExecutionPolicy Bypass -File scripts\generer-cles.ps1
powershell -ExecutionPolicy Bypass -File scripts\dev-bd.ps1
powershell -ExecutionPolicy Bypass -File scripts\dev-serveur.ps1
```

* `generer-cles.ps1` : clés et secrets dans `dev/` (ignoré par Git).
* `dev-bd.ps1` : MariaDB dans Docker (`127.0.0.1:3306`).
* `dev-serveur.ps1` : serveur avec l'API en HTTPS (TLS 1.3) sur `127.0.0.1:8443` et l'UDP sur 8082.

Deux joueurs (refaire les deux dernières commandes avec `client-b.json`) :

```powershell
go build -o bin\client.exe .\cmd\client
powershell -ExecutionPolicy Bypass -File scripts\dev-config-client.ps1
bin\client.exe dev\client-a.json
dotnet run --project interface\EchecsInterface -- dev\client-a.json
```

Le fichier de configuration du client (`client.exemple.json` en donne la forme) se passe en argument.

## Lancer dans le cluster (Kubernetes de Docker Desktop)

```powershell
powershell -ExecutionPolicy Bypass -File scripts\installer-cluster.ps1
powershell -ExecutionPolicy Bypass -File scripts\generer-cles.ps1
powershell -ExecutionPolicy Bypass -File scripts\creer-secrets.ps1
powershell -ExecutionPolicy Bypass -File scripts\deployer.ps1
```

1. `installer-cluster.ps1` : metrics-server v0.9.1 (avec `--kubelet-insecure-tls`) et Envoy Gateway v1.10.0.
2. `generer-cles.ps1` : clés et secrets dans `dev/`.
3. `creer-secrets.ps1` : les Secrets (voir ci-dessous).
4. `deployer.ps1` : `docker build -t tp2echecs/serveur:1.0.0 .` puis `kubectl apply -f k8s`.

Le client se connecte à `127.0.0.1` (UDP 8081, HTTPS 443) :

```powershell
powershell -ExecutionPolicy Bypass -File scripts\dev-config-client.ps1 -Cluster
bin\client.exe dev\client-a-cluster.json
```

## Secrets

Aucun secret n'est commité. Commandes exécutées par `scripts\creer-secrets.ps1` :

```powershell
kubectl -n echecs create secret generic serveur-secrets --from-env-file=dev\secrets.env
kubectl -n echecs create secret generic serveur-cle --from-file=serveur.key=dev\serveur.key
kubectl -n echecs create secret tls gateway-tls --cert=dev\gateway.crt --key=dev\gateway.key
```

| Secret | Contenu |
| --- | --- |
| `serveur-secrets` | `JWT_SECRET`, `JWT_REFRESH_SECRET`, `RELAIS_SECRET`, `DB_PASSWORD` |
| `serveur-cle` | clé privée ECDSA P-256 du serveur (la même dans tous les pods) |
| `gateway-tls` | certificat auto-signé de la Gateway (SAN `127.0.0.1`) et sa clé |

## Coups possibles

`position fen <FEN>` puis `go perft 1` : chaque ligne `e2e4: 1` donne un coup légal, jusqu'à
`Nodes searched:`. Pour l'action 1, le serveur ne garde que les coups qui partent de la case
demandée (les deux premiers caractères du coup UCI). Un coup est valide s'il fait partie de cette liste.

## Détection des fins de partie

Après chaque coup, `position fen <FEN> moves <coup>` puis `d` donnent la nouvelle FEN (`Fen:`) et
l'échec (`Checkers:` non vide). Pour le camp au trait :

| Fin | Méthode |
| --- | --- |
| Mat | `go perft 1` ne donne aucun coup (`Nodes searched: 0`) et `Checkers:` n'est pas vide |
| Pat | aucun coup légal, `Checkers:` vide |
| 50 coups | 5ᵉ champ de la FEN ≥ 100 |
| Répétition | les 4 premiers champs de la FEN paraissent pour la 3ᵉ fois (positions de la partie gardées en base) |
| Matériel insuffisant | codé dans le serveur à partir des pièces de la FEN : aucune pièce, un seul fou, un seul cavalier, ou un fou de chaque côté sur des cases de même couleur |

## Taille de l'image

| Couche | Taille |
| --- | --- |
| Stockfish 19 (réseaux NNUE intégrés) | 101 Mo |
| Serveur Go | 8,8 Mo |
| Base distroless (`static-debian12:nonroot`) | environ 2 Mo |
| **Image** | **environ 112 Mo décompressée, 84 Mo compressée** |

## HPA : justification

* **Minimum 2** : exigé; le relais n'a d'intérêt qu'à plusieurs pods.
* **Maximum 6** : le cluster local n'a qu'un nœud; au-delà, les pods se disputent les mêmes cœurs.
* **Cible 60 % du CPU demandé** : la charge vient surtout de Stockfish (500 ms par coup, appels
  sérialisés); une cible basse ajoute des pods avant que l'attente ne dépasse les renvois du client.

Génération de charge :

```powershell
go build -o bin\charge.exe .\cmd\charge
bin\charge.exe -config dev\client-a-cluster.json -sessions 20 -duree 4m
kubectl -n echecs get hpa serveur -w
```

Observé : 2 → 4 → 6 pods en une minute de charge, puis retour à 2 pods environ 5 minutes après.

## Test de la NetworkPolicy

La base (TCP 3306) et le relais (UDP 9000) n'acceptent que les pods `app=serveur`.

```powershell
powershell -ExecutionPolicy Bypass -File scripts\tester-networkpolicy.ps1
```

| Depuis | Vers | Attendu | Observé |
| --- | --- | --- | --- |
| pod sans étiquette | `bd:3306` | refusé | `Connection timed out` |
| pod sans étiquette | pod serveur, UDP 9000 | refusé | rien dans le journal du serveur |
| pod étiqueté `app=serveur` | `bd:3306` | accepté | `open` |
| pod étiqueté `app=serveur` | pod serveur, UDP 9000 | accepté | `HMAC invalide` dans le journal (le datagramme arrive) |

Sans la NetworkPolicy, le datagramme du pod sans étiquette atteint le relais : c'est donc bien elle qui le bloque.

## Tests

```powershell
go test ./...
dotnet run --project interface\EchecsInterface.Tests
```
