package crypto

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"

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

// ParsePKIXEd25519PublicKey parses an Ed25519 public key in PKIX,
// ASN.1 DER form. Keys in their canonical encoding are parsed without
// invoking the ASN.1 parser.
func ParsePKIXEd25519PublicKey(pkixPublicKey []byte) (ed25519.PublicKey, error) {
	if len(pkixPublicKey) == len(ed25519PKIXPrefix)+ed25519.PublicKeySize && bytes.HasPrefix(pkixPublicKey, ed25519PKIXPrefix) {
		return ed25519.PublicKey(pkixPublicKey[len(ed25519PKIXPrefix):]), nil
	}
	publicKey, err := x509.ParsePKIXPublicKey(pkixPublicKey)
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid PKIX public key")
	}
	ed25519PublicKey, ok := publicKey.(ed25519.PublicKey)
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "Public key is not of type Ed25519")
	}
	return ed25519PublicKey, nil
}
