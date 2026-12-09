package tag

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"

	tag_pb "bonanza.build/pkg/proto/storage/tag"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Key of tags stored in Tag Store.
//
// Keys contain a hash. The method for computing the hash is specific to
// the use case. Even though the protocol does not place restrictions on
// the size of the hash, this implementation only supports hashes that
// are 256 bits in size (e.g., SHA-256).
//
// In order to prevent collisions between different use cases, keys also
// contain a signature public key. The value of the tag needs to be
// signed using the corresponding private key. This permits consumers of
// tags to verify the tag's value. Even though the protocol does not
// place restrictions on which algorithm is used, this implementation
// requires keys to be of type Ed25519.
type Key struct {
	SignaturePublicKey [ed25519.PublicKeySize]byte
	Hash               [sha256.Size]byte
}

// ed25519PKIXPrefix is the DER encoding of a PKIX SubjectPublicKeyInfo
// structure for an Ed25519 public key (RFC 8410), up to the key itself.
// As DER encodings are unique and Ed25519 public keys have a fixed
// size, every Ed25519 public key in PKIX form consists of this prefix,
// followed by the 32 bytes of the key.
var ed25519PKIXPrefix = []byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}

// parseSignaturePublicKey parses an Ed25519 public key in PKIX, ASN.1
// DER form. Tag operations parse the same few keys over and over, so
// the common encoding is handled without invoking the ASN.1 parser.
func parseSignaturePublicKey(der []byte) ([ed25519.PublicKeySize]byte, error) {
	if len(der) == len(ed25519PKIXPrefix)+ed25519.PublicKeySize && bytes.HasPrefix(der, ed25519PKIXPrefix) {
		return [ed25519.PublicKeySize]byte(der[len(ed25519PKIXPrefix):]), nil
	}
	signaturePublicKey, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return [ed25519.PublicKeySize]byte{}, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid signature public key")
	}
	ed25519SignaturePublicKey, ok := signaturePublicKey.(ed25519.PublicKey)
	if !ok {
		return [ed25519.PublicKeySize]byte{}, status.Error(codes.InvalidArgument, "Signature public key is not of type Ed25519")
	}
	return [ed25519.PublicKeySize]byte(ed25519SignaturePublicKey), nil
}

// NewKeyFromProto creates a tag key based on its equivalent Protobuf
// message.
func NewKeyFromProto(m *tag_pb.Key) (Key, error) {
	if m == nil {
		return Key{}, status.Error(codes.InvalidArgument, "No key provided")
	}
	signaturePublicKey, err := parseSignaturePublicKey(m.GetSignaturePublicKey())
	if err != nil {
		return Key{}, err
	}
	hash := m.GetHash()
	if l := len(hash); l != sha256.Size {
		return Key{}, status.Errorf(codes.InvalidArgument, "Hash is %d bytes in size, while %d bytes were expected", l, sha256.Size)
	}
	return Key{
		SignaturePublicKey: signaturePublicKey,
		Hash:               *(*[sha256.Size]byte)(hash),
	}, nil
}

// ToProto converts a tag key to an equivalent Protobuf message.
func (k *Key) ToProto() (*tag_pb.Key, error) {
	// Equivalent to x509.MarshalPKIXPublicKey(), but without
	// invoking the ASN.1 encoder for every key.
	signaturePublicKey := make([]byte, 0, len(ed25519PKIXPrefix)+ed25519.PublicKeySize)
	signaturePublicKey = append(signaturePublicKey, ed25519PKIXPrefix...)
	signaturePublicKey = append(signaturePublicKey, k.SignaturePublicKey[:]...)
	return tag_pb.Key_builder{
		SignaturePublicKey: signaturePublicKey,
		Hash:               k.Hash[:],
	}.Build(), nil
}

// VerifySignature verifies that a signature corresponds to a given tag
// key and value. Upon success, it upgrades the provided value to a
// signed value.
func (k Key) VerifySignature(value Value, signature *[ed25519.SignatureSize]byte) (SignedValue, error) {
	valueSigningInput, err := value.getSigningInput(k.Hash)
	if err != nil {
		return SignedValue{}, util.StatusWrapWithCode(err, codes.InvalidArgument, "Failed to marshal value signing input")
	}
	if !ed25519.Verify(k.SignaturePublicKey[:], valueSigningInput, signature[:]) {
		return SignedValue{}, status.Error(codes.InvalidArgument, "Invalid signature")
	}
	return SignedValue{
		Value:     value,
		Signature: *signature,
	}, nil
}
