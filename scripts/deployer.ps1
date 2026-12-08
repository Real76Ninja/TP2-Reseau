# Construit l'image du serveur et déploie tout le dossier k8s/ dans le cluster de Docker Desktop.
# Prérequis : scripts\installer-cluster.ps1 (metrics-server, Envoy Gateway) et
# scripts\creer-secrets.ps1 (Secrets).
# Usage : powershell -ExecutionPolicy Bypass -File scripts\deployer.ps1
$ErrorActionPreference = 'Stop'
$racine = Split-Path -Parent $PSScriptRoot
$image = 'tp2echecs/serveur:1.0.0'

Push-Location $racine
try {
    docker build -t $image .
    if ($LASTEXITCODE -ne 0) { throw "construction de l'image" }
    kubectl apply -f k8s
    if ($LASTEXITCODE -ne 0) { throw 'kubectl apply' }
    kubectl -n echecs rollout status statefulset/bd --timeout=180s
    kubectl -n echecs rollout restart deployment/serveur   # reprend une image reconstruite sous la même étiquette
    kubectl -n echecs rollout status deployment/serveur --timeout=240s
    kubectl -n echecs get pods,svc,hpa,gateway
} finally { Pop-Location }
