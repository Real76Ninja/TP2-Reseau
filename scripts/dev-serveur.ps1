# Lance le serveur en développement, hors du cluster : API en HTTPS (TLS 1.3) sur 8443 avec le
# certificat de dev/gateway.crt, UDP sur 8082, secrets lus dans dev/secrets.env.
# (Ports différents du cluster, 443 et 8081, pour pouvoir faire tourner les deux à la fois.)
# Usage : powershell -ExecutionPolicy Bypass -File scripts\dev-serveur.ps1
$ErrorActionPreference = 'Stop'

$racine = Split-Path -Parent $PSScriptRoot
$dev = Join-Path $racine 'dev'
foreach ($ligne in Get-Content (Join-Path $dev 'secrets.env')) {
    $nom, $valeur = $ligne -split '=', 2
    if ($nom) { Set-Item -Path "env:$nom" -Value $valeur }
}

$env:API_TLS = 'true'
$env:API_TLS_CERT = Join-Path $dev 'gateway.crt'
$env:API_TLS_CLE = Join-Path $dev 'gateway.key'
$env:PORT_API = '8443'
$env:PORT_UDP = '8082'
$env:CLE_PRIVEE_FICHIER = Join-Path $dev 'serveur.key'
$env:HOTE_RELAIS = ''
if (-not $env:STOCKFISH_CHEMIN) {
    $sf = Get-ChildItem "$env:LOCALAPPDATA\Microsoft\WinGet\Packages" -Recurse -Filter 'stockfish*.exe' -ErrorAction SilentlyContinue |
        Select-Object -First 1 -ExpandProperty FullName
    if ($sf) { $env:STOCKFISH_CHEMIN = $sf }
}

Push-Location $racine
try {
    if ($env:SERVEUR_EXE) { & $env:SERVEUR_EXE } else { go run ./cmd/serveur }
} finally { Pop-Location }
