# Lance le serveur en développement, hors du cluster : API en HTTPS (TLS 1.3) sur 8443 avec le
# certificat de dev/gateway.crt, UDP sur 8082, secrets lus dans dev/secrets.env.
# (Ports différents du cluster, 443 et 8081, pour pouvoir faire tourner les deux à la fois.)
# Usage : powershell -ExecutionPolicy Bypass -File scripts\dev-serveur.ps1
#
# Essai de deux « pods » hors cluster (même base, relais entre les deux) :
#   scripts\dev-serveur.ps1 -Pod pod-1 -PortRelais 9001 -Relais '127.0.0.1:9001,127.0.0.1:9002'
#   scripts\dev-serveur.ps1 -Pod pod-2 -PortApi 8444 -PortUdp 8083 -PortRelais 9002 -Relais '127.0.0.1:9001,127.0.0.1:9002'
param(
    [int]$PortApi = 8443,
    [int]$PortUdp = 8082,
    [int]$PortRelais = 9000,
    [string]$Relais = 'aucun',   # un seul serveur, pas de relais
    [string]$Pod = 'local'
)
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
$env:PORT_API = "$PortApi"
$env:PORT_UDP = "$PortUdp"
$env:PORT_RELAIS = "$PortRelais"
$env:HOSTNAME = $Pod
$env:CLE_PRIVEE_FICHIER = Join-Path $dev 'serveur.key'
$env:HOTE_RELAIS = $Relais
if (-not $env:STOCKFISH_CHEMIN) {
    $sf = Get-ChildItem "$env:LOCALAPPDATA\Microsoft\WinGet\Packages" -Recurse -Filter 'stockfish*.exe' -ErrorAction SilentlyContinue |
        Select-Object -First 1 -ExpandProperty FullName
    if ($sf) { $env:STOCKFISH_CHEMIN = $sf }
}

Push-Location $racine
try {
    if ($env:SERVEUR_EXE) { & $env:SERVEUR_EXE } else { go run ./cmd/serveur }
} finally { Pop-Location }
