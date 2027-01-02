package tag

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"

	"bonanza.build/pkg/crypto"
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

// NewKeyFromProto creates a tag key based on its equivalent Protobuf
// message.
func NewKeyFromProto(m *tag_pb.Key) (Key, error) {
	if m == nil {
		return Key{}, status.Error(codes.InvalidArgument, "No key provided")
	}
	return newKey(m.GetSignaturePublicKey(), m.GetHash())
}

// NewKeyFromView is identical to NewKeyFromProto(), except that the key
// is provided in the form of a view. This is used by messages that are
// stored in the record layout.
func NewKeyFromView(m tag_pb.KeyView) (Key, error) {
	if !m.IsSet() {
		return Key{}, status.Error(codes.InvalidArgument, "No key provided")
	}
	return newKey(m.GetSignaturePublicKey(), m.GetHash())
}

func newKey(pkixSignaturePublicKey, hash []byte) (Key, error) {
	signaturePublicKey, err := crypto.ParsePKIXEd25519PublicKey(pkixSignaturePublicKey)
	if err != nil {
		return Key{}, util.StatusWrap(err, "Invalid signature public key")
	}
	if l := len(hash); l != sha256.Size {
		return Key{}, status.Errorf(codes.InvalidArgument, "Hash is %d bytes in size, while %d bytes were expected", l, sha256.Size)
	}
	return Key{
		SignaturePublicKey: [ed25519.PublicKeySize]byte(signaturePublicKey),
		Hash:               *(*[sha256.Size]byte)(hash),
	}, nil
}

// ToProto converts a tag key to an equivalent Protobuf message.
func (k *Key) ToProto() (*tag_pb.Key, error) {
	return tag_pb.Key_builder{
		SignaturePublicKey: crypto.MarshalPKIXEd25519PublicKey(k.SignaturePublicKey[:]),
		Hash:               k.Hash[:],
	}.Build(), nil
}

// ToBuilder converts a tag key to a message under construction, so that
// it can be stored in the record layout.
func (k *Key) ToBuilder() *tag_pb.KeyBuilder {
	return (&tag_pb.KeyBuilder{}).
		SetSignaturePublicKey(crypto.MarshalPKIXEd25519PublicKey(k.SignaturePublicKey[:])).
		SetHash(k.Hash[:])
}

// Compare returns -1 if the key comes before another key along a total
// order. Conversely, it returns 1 if the key comes after another key. 0
// is returned if both keys are equal.
func (k Key) Compare(other Key) int {
	if c := bytes.Compare(k.SignaturePublicKey[:], other.SignaturePublicKey[:]); c != 0 {
		return c
	}
	return bytes.Compare(k.Hash[:], other.Hash[:])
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
		unvalidated: UnvalidatedSignedValue{
			value:     value,
			signature: *signature,
		},
	}, nil
}
