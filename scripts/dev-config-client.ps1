# Génère les configurations des deux clients (A et B) dans dev/, avec la clé publique du serveur
# et le certificat de la Gateway tirés de dev/. Chaque client a son port de WebSocket, son fichier
# de jeton et son nom d'utilisateur (vide jusqu'à l'inscription).
#   -Cluster : ports du cluster (UDP 8081, HTTPS 443) ; sinon ports de développement (8082, 8443).
#   -Force   : écrase les fichiers existants (le nom d'utilisateur enregistré serait perdu).
# Usage : powershell -ExecutionPolicy Bypass -File scripts\dev-config-client.ps1 [-Cluster] [-Force]
param([switch]$Cluster, [switch]$Force)
$ErrorActionPreference = 'Stop'

$racine = Split-Path -Parent $PSScriptRoot
$dev = Join-Path $racine 'dev'
$pub = [IO.File]::ReadAllText((Join-Path $dev 'serveur.pub'))
$cert = [IO.File]::ReadAllText((Join-Path $dev 'gateway.crt'))
$suffixe = if ($Cluster) { '-cluster' } else { '' }

foreach ($c in @(@{ Nom = 'a'; Port = 9101 }, @{ Nom = 'b'; Port = 9102 })) {
    $fichier = Join-Path $dev "client-$($c.Nom)$suffixe.json"
    if ((Test-Path $fichier) -and -not $Force) {
        Write-Host "$fichier existe déjà (utilisez -Force pour l'écraser)."
        continue
    }
    $config = [ordered]@{
        serveur              = '127.0.0.1'
        port_udp             = if ($Cluster) { 8081 } else { 8082 }
        port_https           = if ($Cluster) { 443 } else { 8443 }
        cle_publique_serveur = $pub
        certificat_gateway   = $cert
        port_websocket       = $c.Port
        fichier_jeton        = "jeton-$($c.Nom)$suffixe.txt"
        origines_autorisees  = @()
        utilisateur          = ''
    }
    $json = $config | ConvertTo-Json
    [IO.File]::WriteAllText($fichier, $json, (New-Object Text.UTF8Encoding $false))
    Write-Host "Configuration écrite : $fichier"
}
