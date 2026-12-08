package udp

import (
	"net"
	"sync"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/chiffrement"
	"tp2echecs/internal/protocole"
)

// Session est l'état d'un client sur ce pod. Elle est accédée par plusieurs goroutines :
//   - traitement sérialise le traitement des requêtes du client (une à la fois, et un renvoi
//     attend la fin du traitement de l'original) ;
//   - mu protège les champs ci-dessous (clés, séquences, dernière réponse, joueur), y compris
//     pendant l'envoi d'un Evenement par une autre goroutine.
//
// Deux verrous distincts évitent un interblocage : pendant que A joue (traitement de A
// verrouillé), le serveur envoie l'événement à B en ne prenant que mu de B.
type Session struct {
	traitement sync.Mutex

	mu         sync.Mutex
	adresse    *net.UDPAddr
	cles       chiffrement.Cles
	pubClient  []byte             // clé publique éphémère du client (renvoi idempotent du HelloResponse)
	hello      []byte             // HelloResponse envoyé, renvoyé tel quel si le HelloRequest est répété
	seqRecu    uint32             // dernier numéro reçu du client
	seqEnvoye  uint32             // dernier numéro envoyé au client
	reponse    *protocole.Message // dernière réponse (sans séquence), pour un renvoi
	dernierMsg time.Time
	signeBD    time.Time // dernière mise à jour de dernier_signe en base
	identifie  bool
	joueur     uuid.UUID
	nom        string
	statut     byte
	fermee     bool
}

// Infos est un instantané de la session, transmis au gestionnaire du jeu.
type Infos struct {
	Joueur      uuid.UUID
	Utilisateur string
	Statut      byte
}

func (s *Session) infos() Infos {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Infos{Joueur: s.joueur, Utilisateur: s.nom, Statut: s.statut}
}

// verdictSequence dit quoi faire d'un numéro de séquence reçu.
type verdictSequence int

const (
	seqNouvelle verdictSequence = iota // plus grand que le dernier : nouvelle requête
	seqRenvoi                          // égal au dernier : renvoyer la dernière réponse
	seqRejet                           // plus petit, ou égal sans réponse gardée : rejet silencieux
)

// examinerSequence applique les règles de l'énoncé : rejeter un numéro qui n'est pas plus grand
// que le dernier reçu, sauf le dernier lui-même quand le client renvoie sa requête.
func examinerSequence(dernier uint32, aReponse bool, recu uint32) verdictSequence {
	switch {
	case recu > dernier:
		return seqNouvelle
	case recu == dernier && aReponse && recu != 0:
		return seqRenvoi
	default:
		return seqRejet
	}
}

// preparer chiffre un message avec le numéro suivant. Appelé avec mu verrouillé.
func (s *Session) preparer(m *protocole.Message) ([]byte, error) {
	s.seqEnvoye++
	copie := *m
	copie.Champs = make(map[byte][][]byte, len(m.Champs)+1)
	for k, v := range m.Champs {
		copie.Champs[k] = v
	}
	copie.FixerSequence(s.seqEnvoye)
	return protocole.Encoder(&copie, &s.cles)
}
