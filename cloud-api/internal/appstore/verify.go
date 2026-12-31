// Package appstore verifies StoreKit 2 signed data (JWS) offline.
//
// Every signed transaction, renewal info and App Store Server Notification is
// an ES256 JWS whose header carries an x5c chain: leaf, Apple intermediate,
// Apple Root CA - G3. Verification follows Apple's App Store Server Library:
// the chain must lead to the pinned Apple root, the leaf and intermediate must
// carry Apple's marker extensions, and the signature must verify with the
// leaf key. Chain validity is evaluated at the payload's signedDate, so old
// but genuine transactions (for example during restore) still verify.
package appstore

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

//go:embed AppleRootCA-G3.cer
var appleRootCAG3 []byte

// AppleRootCAG3SHA256 pins the embedded root (verified against apple.com).
const AppleRootCAG3SHA256 = "63343abfb89a6a03ebb57e9b3f5fa7be7c4f5c756f3017b3a8c488c3653e9179"

var (
	ErrInvalidSignedData = errors.New("invalid app store signed data")

	oidAppleLeafMarker         = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 11, 1}
	oidAppleIntermediateMarker = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 2, 1}
)

const (
	maxSignedDataBytes = 64 << 10
	signedDateLeeway   = 5 * time.Minute
)

// Verifier checks StoreKit signed data against a root pool.
type Verifier struct {
	Roots *x509.CertPool
	Now   func() time.Time
}

// NewVerifier pins Apple Root CA - G3.
func NewVerifier() (Verifier, error) {
	sum := sha256.Sum256(appleRootCAG3)
	if fmt.Sprintf("%x", sum) != AppleRootCAG3SHA256 {
		return Verifier{}, errors.New("embedded apple root certificate does not match its pinned fingerprint")
	}
	root, err := x509.ParseCertificate(appleRootCAG3)
	if err != nil {
		return Verifier{}, fmt.Errorf("parse apple root certificate: %w", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(root)
	return Verifier{Roots: pool}, nil
}

type jwsHeader struct {
	Alg string   `json:"alg"`
	X5C []string `json:"x5c"`
}

// Decode verifies signed and unmarshals its payload into out. The payload
// must contain a positive millisecond "signedDate".
func (v Verifier) Decode(signed string, out any) error {
	if v.Roots == nil || signed == "" || len(signed) > maxSignedDataBytes {
		return ErrInvalidSignedData
	}
	parts := strings.Split(signed, ".")
	if len(parts) != 3 {
		return ErrInvalidSignedData
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ErrInvalidSignedData
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrInvalidSignedData
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != 64 {
		return ErrInvalidSignedData
	}
	var header jwsHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil || header.Alg != "ES256" || len(header.X5C) < 2 || len(header.X5C) > 4 {
		return ErrInvalidSignedData
	}
	var dated struct {
		SignedDate int64 `json:"signedDate"`
	}
	if err := json.Unmarshal(payloadJSON, &dated); err != nil || dated.SignedDate <= 0 {
		return ErrInvalidSignedData
	}
	signedAt := time.UnixMilli(dated.SignedDate).UTC()
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	if signedAt.After(now().Add(signedDateLeeway)) {
		return fmt.Errorf("%w: signed in the future", ErrInvalidSignedData)
	}

	certs := make([]*x509.Certificate, 0, len(header.X5C))
	for _, encoded := range header.X5C {
		der, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return ErrInvalidSignedData
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return ErrInvalidSignedData
		}
		certs = append(certs, cert)
	}
	leaf, intermediate := certs[0], certs[1]
	if !hasExtension(leaf, oidAppleLeafMarker) || !hasExtension(intermediate, oidAppleIntermediateMarker) {
		return fmt.Errorf("%w: missing apple certificate markers", ErrInvalidSignedData)
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         v.Roots,
		Intermediates: intermediates,
		CurrentTime:   signedAt,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err != nil {
		return fmt.Errorf("%w: certificate chain: %v", ErrInvalidSignedData, err)
	}
	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return ErrInvalidSignedData
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(signature[:32])
	s := new(big.Int).SetBytes(signature[32:])
	if !ecdsa.Verify(key, digest[:], r, s) {
		return fmt.Errorf("%w: signature", ErrInvalidSignedData)
	}
	decoder := json.NewDecoder(bytes.NewReader(payloadJSON))
	if err := decoder.Decode(out); err != nil {
		return ErrInvalidSignedData
	}
	return nil
}

func hasExtension(cert *x509.Certificate, oid asn1.ObjectIdentifier) bool {
	for _, extension := range cert.Extensions {
		if extension.Id.Equal(oid) {
			return true
		}
	}
	return false
}

// Transaction is the decoded JWSTransaction payload (fields used here).
type Transaction struct {
	TransactionID         string `json:"transactionId"`
	OriginalTransactionID string `json:"originalTransactionId"`
	BundleID              string `json:"bundleId"`
	ProductID             string `json:"productId"`
	Type                  string `json:"type"`
	PurchaseDate          int64  `json:"purchaseDate"`
	ExpiresDate           int64  `json:"expiresDate"`
	RevocationDate        int64  `json:"revocationDate"`
	AppAccountToken       string `json:"appAccountToken"`
	Environment           string `json:"environment"`
	SignedDate            int64  `json:"signedDate"`
	IsUpgraded            bool   `json:"isUpgraded"`
}

const TypeAutoRenewable = "Auto-Renewable Subscription"

// Notification is the decoded App Store Server Notification V2 payload.
type Notification struct {
	NotificationType string `json:"notificationType"`
	Subtype          string `json:"subtype"`
	NotificationUUID string `json:"notificationUUID"`
	SignedDate       int64  `json:"signedDate"`
	Data             struct {
		BundleID              string `json:"bundleId"`
		Environment           string `json:"environment"`
		SignedTransactionInfo string `json:"signedTransactionInfo"`
	} `json:"data"`
}

// Millis converts an App Store millisecond timestamp; zero stays zero.
func Millis(value int64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(value).UTC()
}
