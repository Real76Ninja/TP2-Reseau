# Génère les clés et secrets de développement dans le dossier dev/ (ignoré par Git).
#  - serveur.key / serveur.pub : paire ECDSA P-256 permanente du serveur (PKCS#8 / PKIX)
#  - gateway.key / gateway.crt : certificat auto-signé de la Gateway, 127.0.0.1 dans le SAN
#  - secrets.env               : JWT_SECRET, JWT_REFRESH_SECRET, RELAIS_SECRET, DB_PASSWORD
# Usage : powershell -ExecutionPolicy Bypass -File scripts\generer-cles.ps1 [-Force]
param([switch]$Force)
$ErrorActionPreference = 'Stop'

$racine = Split-Path -Parent $PSScriptRoot
$dev = Join-Path $racine 'dev'
New-Item -ItemType Directory -Force $dev | Out-Null

if ((Test-Path (Join-Path $dev 'serveur.key')) -and -not $Force) {
    Write-Host "Les clés existent déjà dans $dev (utilisez -Force pour les régénérer)."
    exit 0
}

Push-Location $dev
try {
    # Paire ECDSA permanente du serveur
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out serveur.key
    openssl pkey -in serveur.key -pubout -out serveur.pub

    # Certificat auto-signé de la Gateway (le client s'y connecte par 127.0.0.1)
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes `
        -keyout gateway.key -out gateway.crt -days 365 `
        -subj "/CN=127.0.0.1" -addext "subjectAltName=IP:127.0.0.1"

    # Secrets aléatoires (32 octets = 64 caractères hexadécimaux)
    $lignes = foreach ($nom in 'JWT_SECRET', 'JWT_REFRESH_SECRET', 'RELAIS_SECRET', 'DB_PASSWORD') {
        "$nom=$(openssl rand -hex 32)"
    }
    [System.IO.File]::WriteAllLines((Join-Path $dev 'secrets.env'), $lignes)

    Write-Host "Clés et secrets générés dans $dev"
}
finally {
    Pop-Location
}
