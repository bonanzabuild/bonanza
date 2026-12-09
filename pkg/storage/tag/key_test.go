package tag_test

import (
	"crypto/ed25519"
	"crypto/x509"
	"testing"

	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/tag"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestKeyProtoEncoding(t *testing.T) {
	t.Run("MatchesX509", func(t *testing.T) {
		// The fast path for encoding and parsing public keys
		// must be equivalent to the crypto/x509 package.
		for range 100 {
			publicKey, _, err := ed25519.GenerateKey(nil)
			require.NoError(t, err)
			expectedDER, err := x509.MarshalPKIXPublicKey(publicKey)
			require.NoError(t, err)

			var key tag.Key
			copy(key.SignaturePublicKey[:], publicKey)
			key.Hash[0] = 42
			m, err := key.ToProto()
			require.NoError(t, err)
			require.Equal(t, expectedDER, m.GetSignaturePublicKey())

			parsedKey, err := tag.NewKeyFromProto(m)
			require.NoError(t, err)
			require.Equal(t, key, parsedKey)
		}
	})

	t.Run("InvalidPublicKey", func(t *testing.T) {
		// Keys not matching the fast path are still processed
		// by crypto/x509, which rejects them.
		_, err := tag.NewKeyFromProto(tag_pb.Key_builder{
			SignaturePublicKey: []byte("Hello"),
			Hash:               make([]byte, 32),
		}.Build())
		require.Equal(t, codes.InvalidArgument, status.Code(err))
		testutil.RequirePrefixedStatus(t, status.Error(codes.InvalidArgument, "Invalid signature public key"), err)
	})
}
