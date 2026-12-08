package udp

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"tp2echecs/internal/chiffrement"
	"tp2echecs/internal/client/session"
	"tp2echecs/internal/protocole"
	"tp2echecs/internal/serveur/bd"
	"tp2echecs/internal/serveur/jetons"
)

// ---------------------------------------------------------------------------
// Faux dépôt, faux jeu
// ---------------------------------------------------------------------------

type depotMemoire struct {
	mu        sync.Mutex
	joueurs   map[uuid.UUID]bd.Joueur
	connectes map[uuid.UUID]byte
	marques   int // appels de MarquerConnecte
	retraits  int
}

func (d *depotMemoire) JoueurParUUID(_ context.Context, id uuid.UUID) (bd.Joueur, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	j, ok := d.joueurs[id]
	if !ok {
		return j, bd.ErrIntrouvable
	}
	return j, nil
}
func (d *depotMemoire) MarquerConnecte(_ context.Context, j uuid.UUID, _ string, statut byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.connectes[j] = statut
	d.marques++
	return nil
}
func (d *depotMemoire) SigneDeVie(context.Context, uuid.UUID, string) error { return nil }
func (d *depotMemoire) ChangerStatut(_ context.Context, j uuid.UUID, _ string, statut byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.connectes[j] = statut
	return nil
}
func (d *depotMemoire) RetirerConnecte(_ context.Context, j uuid.UUID, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.connectes, j)
	d.retraits++
	return nil
}

type jeuTest struct {
	JeuIndisponible
	mu      sync.Mutex
	fermees []uuid.UUID
	partie  uuid.UUID
}

func (j *jeuTest) PartieEnCours(context.Context, uuid.UUID) (uuid.UUID, uint32, bool) {
	return j.partie, 7, j.partie != uuid.Nil
}
func (j *jeuTest) StatutChange(_ context.Context, _ uuid.UUID, actif bool) (uuid.UUID, bool) {
	return j.partie, !actif && j.partie != uuid.Nil
}
func (j *jeuTest) SessionFermee(_ context.Context, joueur uuid.UUID) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.fermees = append(j.fermees, joueur)
}

type revocations struct{}

func (revocations) EstRevoque(context.Context, ...string) (bool, error) { return false, nil }

// ---------------------------------------------------------------------------
// Banc d'essai
// ---------------------------------------------------------------------------

type banc struct {
	t       *testing.T
	srv     *Serveur
	cle     *ecdsa.PrivateKey
	jetons  *jetons.Emetteur
	depot   *depotMemoire
	jeu     *jeuTest
	joueur  uuid.UUID
	adresse string
}

func nouveauBanc(t *testing.T, expiration time.Duration) *banc {
	t.Helper()
	cle, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	e, _ := jetons.NouvelEmetteur([]byte(strings.Repeat("a", 32)), []byte(strings.Repeat("b", 32)),
		15*time.Minute, time.Hour, revocations{})
	joueur := uuid.New()
	d := &depotMemoire{
		joueurs:   map[uuid.UUID]bd.Joueur{joueur: {UUID: joueur, Utilisateur: "fou-agile-1234"}},
		connectes: map[uuid.UUID]byte{},
	}
	j := &jeuTest{}
	srv := Nouveau(Options{
		Adresse: "127.0.0.1:0", ClePrivee: cle, Validateur: e, Depot: d, Jeu: j,
		Pod: "pod-test", ExpirationSession: expiration,
	})
	if err := srv.Ouvrir(); err != nil {
		t.Fatal(err)
	}
	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	go srv.Servir(ctx)
	for !srv.Pret() {
		time.Sleep(time.Millisecond)
	}
	return &banc{t: t, srv: srv, cle: cle, jetons: e, depot: d, jeu: j, joueur: joueur,
		adresse: srv.AdresseLocale().String()}
}

func (b *banc) jeton() string {
	p, err := b.jetons.EmettrePaire(b.joueur)
	if err != nil {
		b.t.Fatal(err)
	}
	return p.Acces
}

func loginRequest(jeton string) *protocole.Message {
	return protocole.Nouveau(protocole.TypeLoginRequest).
		AjouterString(protocole.ChampJeton, jeton).
		AjouterByte(protocole.ChampStatut, protocole.StatutActif)
}

// clientIdentifie : session client complète (poignée de main + LoginRequest).
func (b *banc) clientIdentifie() *session.Session {
	b.t.Helper()
	s, err := session.Ouvrir(context.Background(), b.adresse, &b.cle.PublicKey)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(s.Fermer)
	r, err := s.Requete(context.Background(), loginRequest(b.jeton()))
	if err != nil {
		b.t.Fatal(err)
	}
	if code, _ := r.Byte(protocole.ChampCode); code != protocole.CodeSucces {
		b.t.Fatalf("LoginResponse code %d", code)
	}
	return s
}

// brut : client qui contrôle ses numéros de séquence et lit les réponses une à une.
type brut struct {
	t    *testing.T
	conn *net.UDPConn
	cles chiffrement.Cles
}

func (b *banc) brut() *brut {
	b.t.Helper()
	raddr, _ := net.ResolveUDPAddr("udp", b.adresse)
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { conn.Close() })
	c := &brut{t: b.t, conn: conn}

	privee, _ := chiffrement.GenererCleEphemere()
	hello, _ := protocole.Encoder(protocole.Nouveau(protocole.TypeHelloRequest).
		Ajouter(protocole.ChampClePublique, privee.PublicKey().Bytes()), nil)
	conn.Write(hello)
	d := c.lireBrut(time.Second)
	if d == nil {
		b.t.Fatal("pas de HelloResponse")
	}
	m, err := protocole.Decoder(d, protocole.RecuParClient, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	pub, _ := m.Brut(protocole.ChampClePublique)
	c.cles, _ = chiffrement.DeriverCles(privee, pub)
	return c
}

func (c *brut) envoyer(m *protocole.Message, seq uint32) {
	m.FixerSequence(seq)
	d, err := protocole.Encoder(m, &c.cles)
	if err != nil {
		c.t.Fatal(err)
	}
	c.conn.Write(d)
}

func (c *brut) lireBrut(delai time.Duration) []byte {
	tampon := make([]byte, 2048)
	c.conn.SetReadDeadline(time.Now().Add(delai))
	n, err := c.conn.Read(tampon)
	if err != nil {
		return nil
	}
	return append([]byte(nil), tampon[:n]...)
}

// recevoir lit une réponse ; nil si rien n'arrive dans le délai (rejet silencieux).
func (c *brut) recevoir(delai time.Duration) *protocole.Message {
	d := c.lireBrut(delai)
	if d == nil {
		return nil
	}
	m, err := protocole.Decoder(d, protocole.RecuParClient, &c.cles)
	if err != nil {
		c.t.Fatalf("réponse du serveur invalide : %v", err)
	}
	return m
}

func seq(m *protocole.Message) uint32 { s, _ := m.Sequence(); return s }

const silence = 300 * time.Millisecond

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestPoigneeDeMainLoginPing(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	s := b.clientIdentifie()

	pong, err := s.Requete(context.Background(), protocole.Nouveau(protocole.TypePing))
	if err != nil || pong.Type != protocole.TypePong || pong.A(protocole.ChampPartie) {
		t.Fatalf("Pong : %v %+v", err, pong)
	}
	b.jeu.partie = uuid.New()
	pong, _ = s.Requete(context.Background(), protocole.Nouveau(protocole.TypePing))
	if p, _ := pong.UUID(protocole.ChampPartie); p != b.jeu.partie {
		t.Errorf("Pong sans la partie en cours")
	}
	if n, _ := pong.Int(protocole.ChampDemiCoups); n != 7 {
		t.Errorf("Pong : %d demi-coups", n)
	}
	if b.depot.connectes[b.joueur] != protocole.StatutActif {
		t.Error("joueur absent des connectés")
	}
}

// Le client refuse un serveur qui ne signe pas avec la clé permanente attendue.
func TestSignatureVerifieeParLeClient(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	intrus, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if _, err := session.Ouvrir(context.Background(), b.adresse, &intrus.PublicKey); !errors.Is(err, session.ErrSignature) {
		t.Fatalf("erreur %v, ErrSignature attendue", err)
	}
}

func TestHelloRepeteMemeReponse(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	c := b.brut()
	privee, _ := chiffrement.GenererCleEphemere()
	hello, _ := protocole.Encoder(protocole.Nouveau(protocole.TypeHelloRequest).
		Ajouter(protocole.ChampClePublique, privee.PublicKey().Bytes()), nil)
	c.conn.Write(hello)
	r1 := c.lireBrut(time.Second)
	c.conn.Write(hello)
	r2 := c.lireBrut(time.Second)
	if r1 == nil || !bytes.Equal(r1, r2) {
		t.Fatal("un HelloRequest répété doit recevoir le même HelloResponse (mêmes clés)")
	}
}

func TestJetonInvalideCode9(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	c := b.brut()
	c.envoyer(loginRequest("pas.un.jwt"), 1)
	r := c.recevoir(time.Second)
	if code, _ := r.Byte(protocole.ChampCode); r.Type != protocole.TypeLoginResponse || code != protocole.CodeIdentificationRefuse {
		t.Fatalf("code %d, 9 attendu", code)
	}
	// Le client peut réessayer sur la même session avec un jeton valide (numéro suivant).
	c.envoyer(loginRequest(b.jeton()), 2)
	r = c.recevoir(time.Second)
	if code, _ := r.Byte(protocole.ChampCode); code != protocole.CodeSucces {
		t.Fatalf("second LoginRequest : code %d", code)
	}
	if nom, _ := r.String(protocole.ChampUtilisateur); nom != "fou-agile-1234" {
		t.Errorf("nom : %q", nom)
	}
}

func TestRienAvantLogin(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	c := b.brut()
	c.envoyer(protocole.Nouveau(protocole.TypePing), 1)
	if r := c.recevoir(silence); r != nil {
		t.Fatalf("Ping avant LoginRequest accepté : %+v", r)
	}
}

// Séquence et renvoi : le dernier numéro est accepté de nouveau (même contenu, nouveau
// numéro, requête non retraitée) ; un numéro plus petit est rejeté en silence.
func TestSequenceEtRenvoi(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	c := b.brut()

	c.envoyer(loginRequest(b.jeton()), 1)
	r1 := c.recevoir(time.Second)
	if seq(r1) != 1 {
		t.Fatalf("premier message chiffré du serveur : numéro %d, 1 attendu", seq(r1))
	}

	// Renvoi du LoginRequest avec le même numéro (nouveau nonce) : même réponse, numéro 2.
	c.envoyer(loginRequest(b.jeton()), 1)
	r2 := c.recevoir(time.Second)
	if r2 == nil || seq(r2) != 2 {
		t.Fatalf("renvoi : %+v", r2)
	}
	n1, _ := r1.String(protocole.ChampUtilisateur)
	n2, _ := r2.String(protocole.ChampUtilisateur)
	if r2.Type != r1.Type || n1 != n2 {
		t.Error("le renvoi doit porter le même contenu")
	}
	if b.depot.marques != 1 {
		t.Errorf("LoginRequest traité %d fois, une seule attendue", b.depot.marques)
	}

	// Numéro suivant : nouvelle requête.
	c.envoyer(protocole.Nouveau(protocole.TypePing), 2)
	if r := c.recevoir(time.Second); r == nil || r.Type != protocole.TypePong || seq(r) != 3 {
		t.Fatalf("Ping n° 2 : %+v", r)
	}
	// Ancien numéro : rejeté.
	c.envoyer(protocole.Nouveau(protocole.TypePing), 1)
	if r := c.recevoir(silence); r != nil {
		t.Fatalf("numéro 1 après 2 accepté : %+v", r)
	}
	// Un saut de numéro est permis (plus grand que le dernier).
	c.envoyer(protocole.Nouveau(protocole.TypePing), 10)
	if r := c.recevoir(time.Second); r == nil || seq(r) != 4 {
		t.Fatalf("numéro 10 : %+v", r)
	}
}

func TestRejetsSilencieux(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	c := b.brut()
	c.envoyer(loginRequest(b.jeton()), 1)
	c.recevoir(time.Second)

	// Type serveur → client envoyé au serveur.
	c.envoyer(protocole.Nouveau(protocole.TypePong), 2)
	if r := c.recevoir(silence); r != nil {
		t.Error("Pong reçu par le serveur accepté")
	}
	// HMAC altéré.
	m := protocole.Nouveau(protocole.TypePing).FixerSequence(3)
	d, _ := protocole.Encoder(m, &c.cles)
	d[len(d)-1] ^= 1
	c.conn.Write(d)
	if r := c.recevoir(silence); r != nil {
		t.Error("HMAC altéré accepté")
	}
	// Datagramme trop long.
	c.conn.Write(make([]byte, 1500))
	if r := c.recevoir(silence); r != nil {
		t.Error("datagramme de 1500 octets accepté")
	}
	// Après ces rejets, la session fonctionne toujours.
	c.envoyer(protocole.Nouveau(protocole.TypePing), 3)
	if r := c.recevoir(time.Second); r == nil || r.Type != protocole.TypePong {
		t.Error("session inutilisable après des rejets")
	}
}

func TestAdresseInconnueIgnoree(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	raddr, _ := net.ResolveUDPAddr("udp", b.adresse)
	conn, _ := net.DialUDP("udp", nil, raddr)
	defer conn.Close()
	var cles chiffrement.Cles
	d, _ := protocole.Encoder(protocole.Nouveau(protocole.TypePing).FixerSequence(1), &cles)
	conn.Write(d)
	conn.SetReadDeadline(time.Now().Add(silence))
	if _, err := conn.Read(make([]byte, 2048)); err == nil {
		t.Fatal("réponse à un message sans session")
	}
}

// Un événement envoyé entre deux réponses : chaque message a un numéro plus grand.
func TestEvenementEtNumeros(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	s := b.clientIdentifie()

	partie := uuid.New()
	evt := protocole.Nouveau(protocole.TypeEvenement).
		AjouterByte(protocole.ChampTypeEvenement, protocole.EvtNulleProposee).
		AjouterUUID(protocole.ChampPartie, partie)
	if !b.srv.Envoyer(b.joueur, evt) {
		t.Fatal("Envoyer : joueur sans session")
	}
	select {
	case m := <-s.Evenements():
		if p, _ := m.UUID(protocole.ChampPartie); p != partie || seq(m) != 2 {
			t.Fatalf("événement : partie %v, numéro %d", p, seq(m))
		}
	case <-time.After(time.Second):
		t.Fatal("événement non reçu")
	}
	if pong, err := s.Requete(context.Background(), protocole.Nouveau(protocole.TypePing)); err != nil || seq(pong) != 3 {
		t.Fatalf("Pong après l'événement : %v, numéro %d", err, seq(pong))
	}
	if b.srv.Envoyer(uuid.New(), evt) {
		t.Error("Envoyer a réussi pour un joueur sans session")
	}
}

func TestStatutInactifSuspend(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	s := b.clientIdentifie()
	b.jeu.partie = uuid.New()
	r, err := s.Requete(context.Background(), protocole.Nouveau(protocole.TypeStatutRequest).
		AjouterByte(protocole.ChampStatut, protocole.StatutInactif))
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := r.UUID(protocole.ChampPartie); r.Type != protocole.TypeStatutResponse || p != b.jeu.partie {
		t.Fatalf("StatutResponse sans la partie suspendue : %+v", r)
	}
	if b.depot.connectes[b.joueur] != protocole.StatutInactif {
		t.Error("statut non enregistré")
	}
}

func TestNouvelleSessionRemplaceLAncienne(t *testing.T) {
	b := nouveauBanc(t, 30*time.Second)
	ancienne := b.clientIdentifie()
	nouvelle := b.clientIdentifie()

	evt := protocole.Nouveau(protocole.TypeEvenement).
		AjouterByte(protocole.ChampTypeEvenement, protocole.EvtNulleRefusee).AjouterUUID(protocole.ChampPartie, uuid.New())
	b.srv.Envoyer(b.joueur, evt)
	select {
	case <-nouvelle.Evenements():
	case <-time.After(time.Second):
		t.Fatal("la nouvelle session ne reçoit pas l'événement")
	}
	select {
	case <-ancienne.Evenements():
		t.Fatal("l'ancienne session reçoit encore les événements")
	case <-time.After(silence):
	}
	if len(b.jeu.fermees) != 0 {
		t.Error("le remplacement d'une session ne doit pas suspendre la partie")
	}
}

func TestSessionFermeeApresInactivite(t *testing.T) {
	b := nouveauBanc(t, 600*time.Millisecond)
	c := b.brut()
	c.envoyer(loginRequest(b.jeton()), 1)
	c.recevoir(time.Second)

	time.Sleep(1200 * time.Millisecond)
	b.jeu.mu.Lock()
	fermees := append([]uuid.UUID(nil), b.jeu.fermees...)
	b.jeu.mu.Unlock()
	if len(fermees) != 1 || fermees[0] != b.joueur {
		t.Fatalf("SessionFermee : %v", fermees)
	}
	if _, ok := b.depot.connectes[b.joueur]; ok {
		t.Error("joueur encore dans les connectés")
	}
	c.envoyer(protocole.Nouveau(protocole.TypePing), 2)
	if r := c.recevoir(silence); r != nil {
		t.Error("message accepté après la fermeture de la session")
	}
}

func TestExamenSequence(t *testing.T) {
	cas := []struct {
		dernier uint32
		reponse bool
		recu    uint32
		attendu verdictSequence
	}{
		{0, false, 1, seqNouvelle},
		{0, false, 0, seqRejet},
		{5, true, 6, seqNouvelle},
		{5, true, 9, seqNouvelle},
		{5, true, 5, seqRenvoi},
		{5, false, 5, seqRejet},
		{5, true, 4, seqRejet},
	}
	for _, c := range cas {
		if got := examinerSequence(c.dernier, c.reponse, c.recu); got != c.attendu {
			t.Errorf("dernier=%d réponse=%v reçu=%d : %v, %v attendu", c.dernier, c.reponse, c.recu, got, c.attendu)
		}
	}
}
