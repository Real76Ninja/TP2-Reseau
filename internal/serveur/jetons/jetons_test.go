package jetons

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

var (
	cleA = []byte("cle-acces-de-test-au-moins-32-octets!!")
	cleR = []byte("cle-refresh-de-test-au-moins-32-octets")
)

type revocationsMemoire map[string]bool

func (r revocationsMemoire) EstRevoque(_ context.Context, ids ...string) (bool, error) {
	for _, id := range ids {
		if r[id] {
			return true, nil
		}
	}
	return false, nil
}

func emetteur(t *testing.T, r revocationsMemoire) *Emetteur {
	t.Helper()
	e, err := NouvelEmetteur(cleA, cleR, 15*time.Minute, 7*24*time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestClesRefusees(t *testing.T) {
	if _, err := NouvelEmetteur([]byte("courte"), cleR, time.Minute, time.Hour, revocationsMemoire{}); err == nil {
		t.Error("clé trop courte acceptée")
	}
	if _, err := NouvelEmetteur(cleA, cleA, time.Minute, time.Hour, revocationsMemoire{}); err == nil {
		t.Error("même clé pour l'access et le refresh acceptée")
	}
}

func TestPaireValide(t *testing.T) {
	e := emetteur(t, revocationsMemoire{})
	joueur := uuid.New()
	p, err := e.EmettrePaire(joueur)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.ValiderAcces(context.Background(), p.Acces)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Joueur(); got != joueur || c.ID == "" || c.IssuedAt == nil || c.ExpiresAt == nil || c.SID != p.SID {
		t.Fatalf("claims inattendues : %+v", c)
	}
	if d := c.ExpiresAt.Sub(c.IssuedAt.Time); d != 15*time.Minute {
		t.Errorf("durée de l'access token : %v", d)
	}
	r, err := e.ValiderRefresh(context.Background(), p.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	if d := r.ExpiresAt.Sub(r.IssuedAt.Time); d != 7*24*time.Hour {
		t.Errorf("durée du refresh token : %v", d)
	}
}

// Les deux jetons sont signés avec des clés différentes : l'un ne passe pas pour l'autre.
func TestAccesEtRefreshNonInterchangeables(t *testing.T) {
	e := emetteur(t, revocationsMemoire{})
	p, _ := e.EmettrePaire(uuid.New())
	if _, err := e.ValiderAcces(context.Background(), p.Refresh); err == nil {
		t.Error("refresh token accepté comme access token")
	}
	if _, err := e.ValiderRefresh(context.Background(), p.Acces); err == nil {
		t.Error("access token accepté comme refresh token")
	}
}

func claimsDeTest() Claims {
	now := time.Now()
	return Claims{SID: "sid", RegisteredClaims: jwt.RegisteredClaims{
		Subject:   uuid.NewString(),
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
		ID:        uuid.NewString(),
	}}
}

func TestAlgorithmeImpose(t *testing.T) {
	e := emetteur(t, revocationsMemoire{})

	// alg « none » : jamais accepté.
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, claimsDeTest()).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if _, err := e.ValiderAcces(context.Background(), none); err == nil {
		t.Error("jeton alg=none accepté")
	}
	// HS512 avec la bonne clé : refusé, seul HS256 est permis.
	hs512, _ := jwt.NewWithClaims(jwt.SigningMethodHS512, claimsDeTest()).SignedString(cleA)
	if _, err := e.ValiderAcces(context.Background(), hs512); err == nil {
		t.Error("jeton HS512 accepté")
	}
	// HS256 signé avec une autre clé : refusé.
	autre, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claimsDeTest()).SignedString([]byte(strings.Repeat("z", 32)))
	if _, err := e.ValiderAcces(context.Background(), autre); err == nil {
		t.Error("jeton signé avec une autre clé accepté")
	}
}

func TestExpiration(t *testing.T) {
	e := emetteur(t, revocationsMemoire{})
	p, _ := e.EmettrePaire(uuid.New())

	e.maintenant = func() time.Time { return time.Now().Add(16 * time.Minute) }
	if _, err := e.ValiderAcces(context.Background(), p.Acces); err == nil {
		t.Error("access token expiré accepté")
	}

	// Sans exp : refusé (expiration obligatoire).
	e.maintenant = time.Now
	c := claimsDeTest()
	c.ExpiresAt = nil
	sansExp, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(cleA)
	if _, err := e.ValiderAcces(context.Background(), sansExp); err == nil {
		t.Error("jeton sans exp accepté")
	}

	// Sans jti : refusé (claim obligatoire).
	c = claimsDeTest()
	c.ID = ""
	sansJti, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(cleA)
	if _, err := e.ValiderAcces(context.Background(), sansJti); err == nil {
		t.Error("jeton sans jti accepté")
	}

	// sub qui n'est pas un UUID : refusé.
	c = claimsDeTest()
	c.Subject = "admin"
	mauvaisSub, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(cleA)
	if _, err := e.ValiderAcces(context.Background(), mauvaisSub); err == nil {
		t.Error("sub non UUID accepté")
	}
}

func TestRevocation(t *testing.T) {
	rev := revocationsMemoire{}
	e := emetteur(t, rev)
	p, _ := e.EmettrePaire(uuid.New())
	c, _ := e.ValiderAcces(context.Background(), p.Acces)

	rev[c.ID] = true
	if _, err := e.ValiderAcces(context.Background(), p.Acces); !errors.Is(err, ErrJetonRevoque) {
		t.Errorf("jti révoqué : %v", err)
	}

	// La révocation du sid invalide aussi le refresh token de la même connexion.
	delete(rev, c.ID)
	rev[p.SID] = true
	if _, err := e.ValiderRefresh(context.Background(), p.Refresh); !errors.Is(err, ErrJetonRevoque) {
		t.Errorf("sid révoqué (refresh) : %v", err)
	}
}
