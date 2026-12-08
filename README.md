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

*(Sections à compléter : lancement en développement et dans le cluster, création des Secrets,
coups possibles et fins de partie, taille de l'image, HPA, test de la NetworkPolicy.)*
