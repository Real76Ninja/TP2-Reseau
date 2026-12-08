# Démarre MariaDB dans Docker pour le développement (hors du cluster).
# Le mot de passe vient de dev/secrets.env (DB_PASSWORD). Données dans le volume echecs-bd-donnees.
# Usage : powershell -ExecutionPolicy Bypass -File scripts\dev-bd.ps1 [-Supprimer]
param([switch]$Supprimer)
$ErrorActionPreference = 'Stop'

$racine = Split-Path -Parent $PSScriptRoot
$secrets = Join-Path $racine 'dev\secrets.env'
if (-not (Test-Path $secrets)) { throw "dev\secrets.env absent : lancez d'abord scripts\generer-cles.ps1" }
$mdp = (Get-Content $secrets | Where-Object { $_ -like 'DB_PASSWORD=*' }) -replace '^DB_PASSWORD=', ''

if ($Supprimer) {
    docker rm -f echecs-bd 2>$null | Out-Null
    docker volume rm echecs-bd-donnees 2>$null | Out-Null
    Write-Host "Conteneur et données supprimés."
    exit 0
}

$existe = docker ps -a --filter name=^echecs-bd$ --format '{{.Names}}'
if ($existe) {
    docker start echecs-bd | Out-Null
} else {
    docker run -d --name echecs-bd -p 127.0.0.1:3306:3306 `
        -e MARIADB_ROOT_PASSWORD=$mdp -e MARIADB_DATABASE=echecs `
        -e MARIADB_USER=echecs -e MARIADB_PASSWORD=$mdp `
        -v echecs-bd-donnees:/var/lib/mysql mariadb:11.4 | Out-Null
}
Write-Host "MariaDB sur 127.0.0.1:3306 (base echecs, utilisateur echecs)."
