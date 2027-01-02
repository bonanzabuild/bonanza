package crypto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"

	"filippo.io/edwards25519"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ParsePEMWithEd25519PrivateKey parses a PEM block containing an
// Ed25519 private key.
func ParsePEMWithEd25519PrivateKey(input []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(input)
	if block == nil {
		return nil, status.Error(codes.InvalidArgument, "No PEM block found")
	}
	if block.Type != "PRIVATE KEY" {
		return nil, status.Error(codes.InvalidArgument, "PEM block is not of type PRIVATE KEY")
	}
	privateKey, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid private key")
	}
	ed25519PrivateKey, ok := privateKey.(ed25519.PrivateKey)
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "Private key is not of type Ed25519")
	}
	return ed25519PrivateKey, nil
}

// ed25519PKIXPrefix is the DER encoding of a PKIX SubjectPublicKeyInfo
// structure for an Ed25519 public key (RFC 8410), up to the key itself.
// As DER encodings are unique and Ed25519 public keys have a fixed
// size, every Ed25519 public key in PKIX form consists of this prefix,
// followed by the 32 bytes of the key.
var ed25519PKIXPrefix = []byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}

// MarshalPKIXEd25519PublicKey converts an Ed25519 public key to PKIX,
// ASN.1 DER form. It is equivalent to x509.MarshalPKIXPublicKey(), but
// does not invoke the ASN.1 encoder.
func MarshalPKIXEd25519PublicKey(publicKey ed25519.PublicKey) []byte {
	pkixPublicKey := make([]byte, 0, len(ed25519PKIXPrefix)+len(publicKey))
	pkixPublicKey = append(pkixPublicKey, ed25519PKIXPrefix...)
	return append(pkixPublicKey, publicKey...)
}

// checkEd25519PointOrder returns an error if the point of an Ed25519
// public key has a small order. Signatures for such keys can be forged
// without knowing a private key, and ECDH always fails for them.
//
// TODO: Use crypto/ed25519 once it is capable of rejecting such keys.
// https://github.com/golang/go/issues/84614
func checkEd25519PointOrder(point *edwards25519.Point) error {
	var multiple edwards25519.Point
	if multiple.MultByCofactor(point).Equal(edwards25519.NewIdentityPoint()) == 1 {
		return status.Error(codes.InvalidArgument, "Public key has a small order")
	}
	return nil
}

// ParsePKIXEd25519PublicKey parses an Ed25519 public key in PKIX,
// ASN.1 DER form. Keys in their canonical encoding are parsed without
// invoking the ASN.1 parser.
//
// Keys that are not a point on the curve, or whose point has a small
// order, are rejected.
func ParsePKIXEd25519PublicKey(pkixPublicKey []byte) (ed25519.PublicKey, error) {
	var publicKey ed25519.PublicKey
	if len(pkixPublicKey) == len(ed25519PKIXPrefix)+ed25519.PublicKeySize && bytes.HasPrefix(pkixPublicKey, ed25519PKIXPrefix) {
		publicKey = ed25519.PublicKey(pkixPublicKey[len(ed25519PKIXPrefix):])
	} else {
		parsedPublicKey, err := x509.ParsePKIXPublicKey(pkixPublicKey)
		if err != nil {
			return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid PKIX public key")
		}
		ed25519PublicKey, ok := parsedPublicKey.(ed25519.PublicKey)
		if !ok {
			return nil, status.Error(codes.InvalidArgument, "Public key is not of type Ed25519")
		}
		publicKey = ed25519PublicKey
	}

	var point edwards25519.Point
	if _, err := point.SetBytes(publicKey); err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid Ed25519 public key")
	}
	if err := checkEd25519PointOrder(&point); err != nil {
		return nil, err
	}
	return publicKey, nil
}
