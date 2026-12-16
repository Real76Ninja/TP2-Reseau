# Vérifie que la NetworkPolicy est réellement appliquée par le réseau du cluster.
#  1. Un pod quelconque (sans l'étiquette app=serveur) : la base (TCP 3306) doit être injoignable
#     et un datagramme vers le relais (UDP 9000) ne doit jamais arriver au serveur.
#  2. Témoin : le même datagramme envoyé à 8081 (ouvert aux clients) arrive et est journalisé.
#  3. Témoin : depuis un pod étiqueté app=serveur, la base répond et le datagramme arrive au relais
#     (rejeté pour HMAC invalide, ce qui prouve qu'il a traversé la politique).
# Les pods attendent 5 s avant d'envoyer : kindnet met quelques instants à prendre en compte un pod neuf.
# Usage : powershell -ExecutionPolicy Bypass -File scripts\tester-networkpolicy.ps1
$ErrorActionPreference = 'Continue'
$ns = 'echecs'
$image = 'busybox:1.37'
$pod = kubectl -n $ns get pod -l app=serveur,pod-template-hash -o jsonpath='{.items[0].metadata.name}'
$ip = kubectl -n $ns get pod $pod -o jsonpath='{.status.podIP}'
$faux = 'datagramme-de-test-' + ('0' * 70)
Write-Host "Pod du serveur visé : $pod ($ip)"

Write-Host "`n[1] Pod sans étiquette : base et relais doivent être bloqués"
kubectl -n $ns run np-intrus --rm -i --restart=Never --image=$image -- sh -c "sleep 5; nc -zv -w 3 bd 3306; echo $faux-9000 | nc -u -w 1 $ip 9000; echo $faux-8081 | nc -u -w 1 $ip 8081"

Write-Host "`n[2] Pod étiqueté app=serveur : base et relais doivent être joignables"
kubectl -n $ns run np-temoin --rm -i --restart=Never --labels=app=serveur,role=essai --image=$image -- sh -c "sleep 5; nc -zv -w 3 bd 3306; echo $faux-temoin | nc -u -w 1 $ip 9000"

Start-Sleep 2
Write-Host "`n[3] Journal du serveur (attendu : 8081 journalisé, relais rejeté UNE fois, celui du témoin)"
kubectl -n $ns logs $pod --since=40s | Select-String 'rejet'
