package appstore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)

type testChain struct {
	roots    *x509.CertPool
	x5c      []string
	leafKey  *ecdsa.PrivateKey
	leafCert *x509.Certificate
}

func newCert(t *testing.T, template, parent *x509.Certificate, key *ecdsa.PrivateKey, signer *ecdsa.PrivateKey) (*x509.Certificate, []byte) {
	t.Helper()
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, der
}

// buildChain mimics Apple's root → intermediate → leaf chain; the marker
// extensions can be switched off to prove they are enforced.
func buildChain(t *testing.T, leafMarker, intermediateMarker bool, leafNotAfter time.Time) testChain {
	t.Helper()
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	rootKey, interKey, leafKey := key(), key(), key()
	start := testNow.Add(-365 * 24 * time.Hour)
	rootTemplate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Root"}, NotBefore: start, NotAfter: testNow.Add(10 * 365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	root, rootDER := newCert(t, rootTemplate, rootTemplate, rootKey, rootKey)

	interTemplate := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Test WWDR"}, NotBefore: start, NotAfter: testNow.Add(5 * 365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	if intermediateMarker {
		interTemplate.ExtraExtensions = []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 2, 1}, Value: []byte{0x05, 0x00}}}
	}
	inter, interDER := newCert(t, interTemplate, root, interKey, rootKey)

	leafTemplate := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "Test StoreKit Leaf"}, NotBefore: start, NotAfter: leafNotAfter, KeyUsage: x509.KeyUsageDigitalSignature}
	if leafMarker {
		leafTemplate.ExtraExtensions = []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 11, 1}, Value: []byte{0x05, 0x00}}}
	}
	leaf, leafDER := newCert(t, leafTemplate, inter, leafKey, interKey)
	_ = inter

	pool := x509.NewCertPool()
	pool.AddCert(root)
	enc := base64.StdEncoding.EncodeToString
	return testChain{roots: pool, x5c: []string{enc(leafDER), enc(interDER), enc(rootDER)}, leafKey: leafKey, leafCert: leaf}
}

func (c testChain) sign(t *testing.T, payload any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "ES256", "x5c": c.x5c})
	body, _ := json.Marshal(payload)
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, c.leafKey, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func sampleTransaction() map[string]any {
	return map[string]any{
		"transactionId":         "2000000000000002",
		"originalTransactionId": "2000000000000001",
		"bundleId":              "com.livetrans.ios",
		"productId":             "com.livetrans.pro.monthly",
		"type":                  TypeAutoRenewable,
		"purchaseDate":          testNow.Add(-time.Hour).UnixMilli(),
		"expiresDate":           testNow.Add(30 * 24 * time.Hour).UnixMilli(),
		"appAccountToken":       "5b1d2c1e-8b0e-4a5d-9a4e-1f2d3c4b5a69",
		"environment":           "Sandbox",
		"signedDate":            testNow.Add(-time.Minute).UnixMilli(),
	}
}

func verifierFor(c testChain) Verifier {
	return Verifier{Roots: c.roots, Now: func() time.Time { return testNow }}
}

func TestDecodeVerifiesAppleShapedChain(t *testing.T) {
	chain := buildChain(t, true, true, testNow.Add(365*24*time.Hour))
	var tx Transaction
	if err := verifierFor(chain).Decode(chain.sign(t, sampleTransaction()), &tx); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if tx.OriginalTransactionID != "2000000000000001" || tx.ProductID != "com.livetrans.pro.monthly" || tx.Type != TypeAutoRenewable ||
		!Millis(tx.ExpiresDate).Equal(testNow.Add(30*24*time.Hour)) || tx.AppAccountToken == "" || tx.Environment != "Sandbox" {
		t.Fatalf("transaction = %+v", tx)
	}
}

func TestDecodeChecksChainAtSignedDate(t *testing.T) {
	// The leaf expired after the transaction was signed: still genuine.
	chain := buildChain(t, true, true, testNow.Add(-24*time.Hour))
	payload := sampleTransaction()
	payload["signedDate"] = testNow.Add(-48 * time.Hour).UnixMilli()
	var tx Transaction
	if err := verifierFor(chain).Decode(chain.sign(t, payload), &tx); err != nil {
		t.Fatalf("decode old transaction: %v", err)
	}
	// Signed after the leaf expired: rejected.
	payload["signedDate"] = testNow.Add(-time.Hour).UnixMilli()
	if err := verifierFor(chain).Decode(chain.sign(t, payload), &tx); !errors.Is(err, ErrInvalidSignedData) {
		t.Fatalf("err = %v", err)
	}
}

func TestDecodeRejectsForgeries(t *testing.T) {
	good := buildChain(t, true, true, testNow.Add(365*24*time.Hour))
	other := buildChain(t, true, true, testNow.Add(365*24*time.Hour))
	signed := good.sign(t, sampleTransaction())
	parts := strings.Split(signed, ".")
	tamperedPayload := sampleTransaction()
	tamperedPayload["productId"] = "com.livetrans.max.yearly"

	cases := map[string]func() (Verifier, string){
		"untrusted root": func() (Verifier, string) { return verifierFor(good), other.sign(t, sampleTransaction()) },
		"tampered payload": func() (Verifier, string) {
			body, _ := json.Marshal(tamperedPayload)
			return verifierFor(good), parts[0] + "." + base64.RawURLEncoding.EncodeToString(body) + "." + parts[2]
		},
		"missing leaf marker": func() (Verifier, string) {
			c := buildChain(t, false, true, testNow.Add(time.Hour*24))
			return verifierFor(c), c.sign(t, sampleTransaction())
		},
		"missing intermediate marker": func() (Verifier, string) {
			c := buildChain(t, true, false, testNow.Add(time.Hour*24))
			return verifierFor(c), c.sign(t, sampleTransaction())
		},
		"alg none": func() (Verifier, string) {
			header, _ := json.Marshal(map[string]any{"alg": "none", "x5c": good.x5c})
			return verifierFor(good), base64.RawURLEncoding.EncodeToString(header) + "." + parts[1] + "." + parts[2]
		},
		"short chain": func() (Verifier, string) {
			header, _ := json.Marshal(map[string]any{"alg": "ES256", "x5c": good.x5c[:1]})
			return verifierFor(good), base64.RawURLEncoding.EncodeToString(header) + "." + parts[1] + "." + parts[2]
		},
		"signed in the future": func() (Verifier, string) {
			p := sampleTransaction()
			p["signedDate"] = testNow.Add(time.Hour).UnixMilli()
			return verifierFor(good), good.sign(t, p)
		},
		"missing signedDate": func() (Verifier, string) {
			p := sampleTransaction()
			delete(p, "signedDate")
			return verifierFor(good), good.sign(t, p)
		},
		"garbage":   func() (Verifier, string) { return verifierFor(good), "a.b.c" },
		"no roots":  func() (Verifier, string) { return Verifier{}, signed },
		"two parts": func() (Verifier, string) { return verifierFor(good), parts[0] + "." + parts[1] },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			verifier, token := build()
			var tx Transaction
			if err := verifier.Decode(token, &tx); !errors.Is(err, ErrInvalidSignedData) {
				t.Fatalf("err = %v, want ErrInvalidSignedData", err)
			}
		})
	}
}

func TestEmbeddedAppleRootIsPinned(t *testing.T) {
	verifier, err := NewVerifier()
	if err != nil || verifier.Roots == nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	// A chain from any other root must not verify against Apple's pool.
	chain := buildChain(t, true, true, testNow.Add(24*time.Hour))
	verifier.Now = func() time.Time { return testNow }
	var tx Transaction
	if err := verifier.Decode(chain.sign(t, sampleTransaction()), &tx); !errors.Is(err, ErrInvalidSignedData) {
		t.Fatalf("self-made chain accepted by pinned Apple root: %v", err)
	}
}
