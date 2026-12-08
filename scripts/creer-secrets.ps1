# Crée les Secrets du cluster à partir des fichiers de dev/ (générés par scripts/generer-cles.ps1).
# Aucun secret n'est commité : ces commandes sont la seule source des Secrets.
# Usage : powershell -ExecutionPolicy Bypass -File scripts\creer-secrets.ps1
$ErrorActionPreference = 'Stop'
$racine = Split-Path -Parent $PSScriptRoot
$dev = Join-Path $racine 'dev'

kubectl create namespace echecs --dry-run=client -o yaml | kubectl apply -f -

# JWT_SECRET, JWT_REFRESH_SECRET, RELAIS_SECRET, DB_PASSWORD (une ligne NOM=valeur chacun)
kubectl -n echecs create secret generic serveur-secrets `
    --from-env-file="$dev\secrets.env" --dry-run=client -o yaml | kubectl apply -f -

# Clé privée ECDSA du serveur, la même dans tous les pods (montée en fichier)
kubectl -n echecs create secret generic serveur-cle `
    --from-file=serveur.key="$dev\serveur.key" --dry-run=client -o yaml | kubectl apply -f -

# Certificat auto-signé de la Gateway (127.0.0.1 dans le SAN), Secret de type tls
kubectl -n echecs create secret tls gateway-tls `
    --cert="$dev\gateway.crt" --key="$dev\gateway.key" --dry-run=client -o yaml | kubectl apply -f -

kubectl -n echecs get secrets
