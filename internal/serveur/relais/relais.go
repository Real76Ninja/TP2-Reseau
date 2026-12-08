// Paquet relais : prévient les autres pods du serveur par UDP (port 9000, Service headless
// serveur-interne). Chaque pod ne détient que ses propres sessions ; quand un événement est
// destiné à un joueur dont la session est ailleurs, on l'envoie à tous les pods et celui qui
// détient la session le chiffre et le livre.
//
// Format d'un datagramme (libre, il ne circule qu'entre nos pods) :
//
//	version 1 | genre 1 | horodatage 8 (ms Unix, BE) | nonce 8 | instance 8 | joueur 16 |
//	type 1 | champs (protocole.EncoderChamps) | HMAC-SHA256 32
//
// Le HMAC (clé : RELAIS_SECRET) couvre tout ce qui précède. Un datagramme dont le HMAC est
// invalide, ou dont l'horodatage s'écarte de plus de 10 secondes, est rejeté ; un nonce déjà vu
// dans les 10 dernières secondes aussi (rejeu). Un datagramme perdu n'est pas renvoyé : le Pong
// (demi-coups joués) et l'action 7 permettent au client de se resynchroniser depuis la base.
package relais

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/chiffrement"
	"tp2echecs/internal/protocole"
)

const (
	version         = 1
	genreEvenement  = 1 // livrer un message au joueur
	genreSession    = 2 // le joueur a ouvert une nouvelle session ailleurs : fermer l'ancienne
	tailleEntete    = 1 + 1 + 8 + 8 + 8 + 16 + 1
	tailleHMAC      = 32
	tailleMax       = 1400
	FenetreValidite = 10 * time.Second
	delaiResolution = 2 * time.Second
	tailleFileEnvoi = 1024
)

// Erreurs de vérification.
var (
	ErrTaille  = errors.New("relais : taille invalide")
	ErrHMAC    = errors.New("relais : HMAC invalide")
	ErrPerime  = errors.New("relais : horodatage hors de la fenêtre de 10 s")
	ErrRejeu   = errors.New("relais : message rejoué")
	ErrVersion = errors.New("relais : version ou genre inconnu")
)

// Local est le serveur UDP de ce pod (les sessions qu'il détient).
type Local interface {
	Envoyer(joueur uuid.UUID, m *protocole.Message) bool
	FermerSessionDe(joueur uuid.UUID)
}

// Options du relais.
type Options struct {
	Port   int    // 9000
	Hote   string // serveur-interne ; vide : un seul pod, pas de relais
	Secret []byte // RELAIS_SECRET (au moins 32 octets)
	Local  Local
}

// Relais envoie et reçoit les messages entre pods.
type Relais struct {
	opt      Options
	instance [8]byte // distingue ce processus : il ignore ses propres messages de session
	conn     *net.UDPConn
	file     chan []byte

	mu  sync.Mutex
	vus map[[8]byte]time.Time // nonces des 10 dernières secondes

	// Resoudre retourne les adresses (ip:port) de tous les pods ; remplaçable dans les tests.
	Resoudre   func(ctx context.Context) ([]string, error)
	maintenant func() time.Time
}

// Nouveau prépare le relais (sans ouvrir le port).
func Nouveau(o Options) *Relais {
	r := &Relais{opt: o, file: make(chan []byte, tailleFileEnvoi), vus: map[[8]byte]time.Time{}, maintenant: time.Now}
	_, _ = rand.Read(r.instance[:])
	r.Resoudre = r.resoudreDNS
	return r
}

// Actif indique si d'autres pods peuvent exister (HOTE_RELAIS défini).
func (r *Relais) Actif() bool { return r.opt.Hote != "" }

// Ouvrir écoute sur le port du relais (toutes les interfaces : les autres pods doivent le joindre ;
// la NetworkPolicy limite l'accès aux pods du serveur).
func (r *Relais) Ouvrir() error {
	if !r.Actif() {
		return nil
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: r.opt.Port})
	if err != nil {
		return err
	}
	r.conn = conn
	return nil
}

// AdresseLocale retourne l'adresse d'écoute (tests).
func (r *Relais) AdresseLocale() *net.UDPAddr {
	if r.conn == nil {
		return nil
	}
	return r.conn.LocalAddr().(*net.UDPAddr)
}

// Servir reçoit les messages des autres pods et envoie ceux de la file, jusqu'à l'annulation.
func (r *Relais) Servir(ctx context.Context) error {
	if r.conn == nil {
		<-ctx.Done()
		return nil
	}
	go r.envoyer(ctx)
	go func() {
		<-ctx.Done()
		r.conn.Close()
	}()
	slog.Info("relais à l'écoute", "port", r.opt.Port, "hote", r.opt.Hote)
	tampon := make([]byte, 2048)
	for {
		n, de, err := r.conn.ReadFromUDP(tampon)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.Warn("relais : lecture", "erreur", err)
			continue
		}
		r.recevoir(tampon[:n], de)
	}
}

func (r *Relais) recevoir(d []byte, de *net.UDPAddr) {
	genre, instance, joueur, m, err := r.verifier(d)
	if err != nil {
		slog.Warn("relais : message rejeté", "de", de.String(), "erreur", err)
		return
	}
	switch genre {
	case genreEvenement:
		if r.opt.Local.Envoyer(joueur, m) {
			slog.Debug("relais : événement livré", "joueur", joueur, "type", protocole.NomType(m.Type))
		}
	case genreSession:
		if instance != r.instance { // notre propre annonce nous revient aussi
			r.opt.Local.FermerSessionDe(joueur)
		}
	}
}

// Livrer livre un événement au joueur : à sa session locale s'il en a une ici, sinon par le relais
// (implémente jeu.Livreur).
func (r *Relais) Livrer(joueur uuid.UUID, m *protocole.Message) {
	if r.opt.Local.Envoyer(joueur, m) || !r.Actif() {
		return
	}
	r.mettreEnFile(genreEvenement, joueur, m)
}

// SessionOuverte annonce aux autres pods que le joueur a une nouvelle session ici : celui qui
// détient l'ancienne la ferme (implémente udp.Relais).
func (r *Relais) SessionOuverte(joueur uuid.UUID) {
	if r.Actif() {
		r.mettreEnFile(genreSession, joueur, protocole.Nouveau(protocole.TypeEvenement))
	}
}

func (r *Relais) mettreEnFile(genre byte, joueur uuid.UUID, m *protocole.Message) {
	d, err := r.construire(genre, joueur, m)
	if err != nil {
		slog.Error("relais : construction", "erreur", err)
		return
	}
	select {
	case r.file <- d:
	default:
		slog.Warn("relais : file pleine, message perdu", "joueur", joueur)
	}
}

// envoyer vide la file dans l'ordre (un seul expéditeur : un coup arrive avant la fin de partie).
func (r *Relais) envoyer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case d := <-r.file:
			cible, cancel := context.WithTimeout(ctx, delaiResolution)
			adresses, err := r.Resoudre(cible)
			cancel()
			if err != nil {
				slog.Warn("relais : résolution des pods", "hote", r.opt.Hote, "erreur", err)
				continue
			}
			for _, a := range adresses {
				ua, err := net.ResolveUDPAddr("udp", a)
				if err != nil {
					continue
				}
				if _, err := r.conn.WriteToUDP(d, ua); err != nil {
					slog.Warn("relais : envoi", "vers", a, "erreur", err)
				}
			}
		}
	}
}

// resoudreDNS : le DNS d'un Service headless renvoie l'adresse de chaque pod (la nôtre comprise).
// Pour un essai hors cluster, HOTE_RELAIS peut aussi être une liste « hote:port,hote:port ».
func (r *Relais) resoudreDNS(ctx context.Context) ([]string, error) {
	if strings.Contains(r.opt.Hote, ":") {
		return strings.Split(r.opt.Hote, ","), nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, r.opt.Hote)
	if err != nil {
		return nil, err
	}
	adresses := make([]string, 0, len(ips))
	for _, ip := range ips {
		adresses = append(adresses, net.JoinHostPort(ip.IP.String(), strconv.Itoa(r.opt.Port)))
	}
	return adresses, nil
}

// construire encode et authentifie un datagramme.
func (r *Relais) construire(genre byte, joueur uuid.UUID, m *protocole.Message) ([]byte, error) {
	champs, err := protocole.EncoderChamps(m.Champs)
	if err != nil {
		return nil, err
	}
	d := make([]byte, 0, tailleEntete+len(champs)+tailleHMAC)
	d = append(d, version, genre)
	d = binary.BigEndian.AppendUint64(d, uint64(r.maintenant().UnixMilli()))
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	d = append(d, nonce[:]...)
	d = append(d, r.instance[:]...)
	d = append(d, joueur[:]...)
	d = append(d, m.Type)
	d = append(d, champs...)
	d = append(d, chiffrement.HMAC(r.opt.Secret, d)...)
	if len(d) > tailleMax {
		return nil, fmt.Errorf("%w : %d octets", ErrTaille, len(d))
	}
	return d, nil
}

// verifier contrôle le HMAC (avant toute lecture du contenu), l'horodatage et le rejeu.
func (r *Relais) verifier(d []byte) (genre byte, instance [8]byte, joueur uuid.UUID, m *protocole.Message, err error) {
	if len(d) < tailleEntete+tailleHMAC || len(d) > tailleMax {
		return 0, instance, joueur, nil, ErrTaille
	}
	contenu, mac := d[:len(d)-tailleHMAC], d[len(d)-tailleHMAC:]
	if !chiffrement.VerifierHMAC(r.opt.Secret, contenu, mac) {
		return 0, instance, joueur, nil, ErrHMAC
	}
	if contenu[0] != version || (contenu[1] != genreEvenement && contenu[1] != genreSession) {
		return 0, instance, joueur, nil, ErrVersion
	}
	genre = contenu[1]
	horodatage := time.UnixMilli(int64(binary.BigEndian.Uint64(contenu[2:10])))
	maintenant := r.maintenant()
	if ecart := maintenant.Sub(horodatage); ecart > FenetreValidite || ecart < -FenetreValidite {
		return 0, instance, joueur, nil, ErrPerime
	}
	var nonce [8]byte
	copy(nonce[:], contenu[10:18])
	if !r.noter(nonce, maintenant) {
		return 0, instance, joueur, nil, ErrRejeu
	}
	copy(instance[:], contenu[18:26])
	copy(joueur[:], contenu[26:42])
	champs, err := protocole.DecoderChamps(contenu[43:])
	if err != nil {
		return 0, instance, joueur, nil, err
	}
	return genre, instance, joueur, &protocole.Message{Type: contenu[42], Champs: champs}, nil
}

// noter retient le nonce ; false s'il a déjà été vu dans la fenêtre.
func (r *Relais) noter(nonce [8]byte, maintenant time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.vus) > 4096 {
		for n, t := range r.vus {
			if maintenant.Sub(t) > 2*FenetreValidite {
				delete(r.vus, n)
			}
		}
	}
	if t, ok := r.vus[nonce]; ok && maintenant.Sub(t) <= 2*FenetreValidite {
		return false
	}
	r.vus[nonce] = maintenant
	return true
}
