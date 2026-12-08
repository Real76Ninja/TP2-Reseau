// Package session est le côté client du protocole UDP : un seul socket (net.DialUDP) pour
// toute la session, poignée de main avec vérification de la signature du serveur, une seule
// requête en attente à la fois, renvoi après 1 s avec le même numéro (nouveau nonce), session
// perdue après 3 essais sans réponse, et réception des Evenement.
package session

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"tp2echecs/internal/chiffrement"
	"tp2echecs/internal/protocole"
)

// Réglages imposés par l'énoncé.
const (
	DelaiRenvoi = time.Second
	Essais      = 3
)

// ErrSessionPerdue : aucune réponse après 3 essais (ou session fermée) : refaire une poignée de main.
var ErrSessionPerdue = errors.New("session perdue")

// ErrSignature : la signature du HelloResponse est invalide (serveur usurpé).
var ErrSignature = errors.New("signature du serveur invalide")

// Session est une session UDP chiffrée avec le serveur.
type Session struct {
	conn *net.UDPConn
	cles chiffrement.Cles

	requete sync.Mutex // une seule requête en attente à la fois

	mu        sync.Mutex
	seqEnvoye uint32
	seqRecu   uint32
	attendu   byte // type de réponse attendu (0 : aucune requête en attente)
	reponses  chan *protocole.Message
	fermee    bool

	evenements chan *protocole.Message
	fin        chan struct{}
	finUnique  sync.Once
}

// Ouvrir fait la poignée de main avec le serveur et retourne la session chiffrée.
func Ouvrir(ctx context.Context, adresse string, pubServeur *ecdsa.PublicKey) (*Session, error) {
	raddr, err := net.ResolveUDPAddr("udp", adresse)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return nil, err
	}
	s := &Session{
		conn:       conn,
		reponses:   make(chan *protocole.Message, 1),
		evenements: make(chan *protocole.Message, 64),
		fin:        make(chan struct{}),
	}
	if err := s.poigneeDeMain(ctx, pubServeur); err != nil {
		conn.Close()
		return nil, err
	}
	go s.lire()
	return s, nil
}

func (s *Session) poigneeDeMain(ctx context.Context, pubServeur *ecdsa.PublicKey) error {
	privee, err := chiffrement.GenererCleEphemere()
	if err != nil {
		return err
	}
	pubClient := privee.PublicKey().Bytes()
	hello, err := protocole.Encoder(protocole.Nouveau(protocole.TypeHelloRequest).
		Ajouter(protocole.ChampClePublique, pubClient), nil)
	if err != nil {
		return err
	}

	tampon := make([]byte, 2048)
	for essai := 0; essai < Essais; essai++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.conn.Write(hello); err != nil {
			return err
		}
		fin := time.Now().Add(DelaiRenvoi)
		for {
			s.conn.SetReadDeadline(fin)
			n, err := s.conn.Read(tampon)
			if err != nil {
				break // délai écoulé (ou ICMP « port injoignable ») : on renvoie
			}
			m, err := protocole.Decoder(tampon[:n], protocole.RecuParClient, nil)
			if err != nil || m.Type != protocole.TypeHelloResponse {
				continue // rejeté en silence
			}
			if code, _ := m.Byte(protocole.ChampCode); code != protocole.CodeSucces {
				return fmt.Errorf("poignée de main refusée (code %d)", code)
			}
			pubSrv, _ := m.Brut(protocole.ChampClePublique)
			sig, _ := m.Brut(protocole.ChampSignature)
			if !chiffrement.VerifierPoigneeDeMain(pubServeur, pubClient, pubSrv, sig) {
				return ErrSignature // met fin à la session : n'importe qui pourrait se faire passer pour le serveur
			}
			s.cles, err = chiffrement.DeriverCles(privee, pubSrv)
			s.conn.SetReadDeadline(time.Time{})
			return err
		}
	}
	return fmt.Errorf("%w : aucun HelloResponse", ErrSessionPerdue)
}

// Requete envoie une requête et attend sa réponse. Sans réponse après 1 s, elle renvoie la
// même requête avec le même numéro (chiffrée avec un nouveau nonce) ; après 3 essais, la
// session est perdue.
func (s *Session) Requete(ctx context.Context, m *protocole.Message) (*protocole.Message, error) {
	s.requete.Lock()
	defer s.requete.Unlock()

	s.mu.Lock()
	if s.fermee {
		s.mu.Unlock()
		return nil, ErrSessionPerdue
	}
	s.seqEnvoye++
	m.FixerSequence(s.seqEnvoye)
	s.attendu = typeReponse(m.Type)
	// Une réponse en double d'une requête précédente (renvoi) ne doit pas être prise pour celle-ci.
	select {
	case <-s.reponses:
	default:
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.attendu = 0
		s.mu.Unlock()
	}()

	for essai := 0; essai < Essais; essai++ {
		d, err := protocole.Encoder(m, &s.cles) // nouveau nonce à chaque essai
		if err != nil {
			return nil, err
		}
		if _, err := s.conn.Write(d); err != nil {
			slog.Debug("écriture UDP", "erreur", err)
		}
		minuterie := time.NewTimer(DelaiRenvoi)
		select {
		case r := <-s.reponses:
			minuterie.Stop()
			return r, nil
		case <-minuterie.C:
			continue
		case <-s.fin:
			minuterie.Stop()
			return nil, ErrSessionPerdue
		case <-ctx.Done():
			minuterie.Stop()
			return nil, ctx.Err()
		}
	}
	s.Fermer()
	return nil, ErrSessionPerdue
}

// Evenements reçoit les Evenement envoyés par le serveur sans requête.
func (s *Session) Evenements() <-chan *protocole.Message { return s.evenements }

// Fin est fermé quand la session est fermée ou perdue.
func (s *Session) Fin() <-chan struct{} { return s.fin }

// Fermer ferme le socket. Les clés éphémères sont abandonnées (confidentialité persistante).
func (s *Session) Fermer() {
	s.finUnique.Do(func() {
		s.mu.Lock()
		s.fermee = true
		s.mu.Unlock()
		close(s.fin)
		s.conn.Close()
	})
}

// lire reçoit les datagrammes : rejet silencieux de tout message invalide (taille, HMAC,
// déchiffrement, type client → serveur, champ obligatoire) ou dont le numéro n'est pas plus
// grand que le dernier reçu.
func (s *Session) lire() {
	tampon := make([]byte, 2048)
	for {
		n, err := s.conn.Read(tampon)
		if err != nil {
			s.mu.Lock()
			fermee := s.fermee
			s.mu.Unlock()
			if fermee {
				return
			}
			continue // ex. ICMP « port injoignable » : les renvois s'en chargent
		}
		m, err := protocole.Decoder(tampon[:n], protocole.RecuParClient, &s.cles)
		if err != nil {
			slog.Debug("message rejeté", "raison", err)
			continue
		}
		seq, _ := m.Sequence()

		s.mu.Lock()
		if seq <= s.seqRecu {
			s.mu.Unlock()
			slog.Debug("message rejeté : séquence", "recu", seq, "dernier", s.seqRecu)
			continue
		}
		s.seqRecu = seq
		attendu := s.attendu
		s.mu.Unlock()

		if m.Type == protocole.TypeEvenement {
			select {
			case s.evenements <- m:
			default:
				slog.Warn("événement perdu : file pleine")
			}
			continue
		}
		if m.Type == attendu {
			select {
			case s.reponses <- m:
			default:
			}
		}
	}
}

func typeReponse(t byte) byte {
	switch t {
	case protocole.TypeLoginRequest:
		return protocole.TypeLoginResponse
	case protocole.TypePing:
		return protocole.TypePong
	case protocole.TypeGameRequest:
		return protocole.TypeGameResponse
	case protocole.TypeActionRequest:
		return protocole.TypeActionResponse
	case protocole.TypeStatutRequest:
		return protocole.TypeStatutResponse
	}
	return 0
}
