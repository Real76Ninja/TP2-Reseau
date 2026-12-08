# Installe les composants du cluster nécessaires au TP2 (Kubernetes de Docker Desktop) :
#  - metrics-server (pour le HPA), avec --kubelet-insecure-tls : sur un cluster local, les
#    certificats des kubelets ne sont pas signés par l'autorité du cluster (cours 17).
#  - Envoy Gateway (implémentation de l'API Gateway).
# Usage : powershell -ExecutionPolicy Bypass -File scripts\installer-cluster.ps1
$ErrorActionPreference = 'Stop'

$metricsVersion = 'v0.9.1'
$envoyVersion   = 'v1.10.0'

kubectl config use-context docker-desktop

Write-Host "== metrics-server $metricsVersion"
kubectl apply -f "https://github.com/kubernetes-sigs/metrics-server/releases/download/$metricsVersion/components.yaml"
$patch = '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
$args0 = kubectl -n kube-system get deployment metrics-server -o jsonpath='{.spec.template.spec.containers[0].args}'
if ($args0 -notmatch 'kubelet-insecure-tls') {
    # Passé par un fichier : PowerShell 5.1 retire les guillemets des arguments JSON
    $fichier = [IO.Path]::GetTempFileName()
    [IO.File]::WriteAllText($fichier, $patch)
    kubectl -n kube-system patch deployment metrics-server --type=json --patch-file $fichier
    Remove-Item $fichier
}

Write-Host "== Envoy Gateway $envoyVersion"
kubectl apply --server-side -f "https://github.com/envoyproxy/gateway/releases/download/$envoyVersion/install.yaml"

Write-Host "== Attente des déploiements"
kubectl -n kube-system rollout status deployment/metrics-server --timeout=180s
kubectl -n envoy-gateway-system rollout status deployment/envoy-gateway --timeout=300s
Write-Host "Cluster prêt."
