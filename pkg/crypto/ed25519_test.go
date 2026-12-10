package crypto_test

import (
	"crypto/ed25519"
	"crypto/x509"
	"testing"

	"bonanza.build/pkg/crypto"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPKIXEd25519PublicKey(t *testing.T) {
	t.Run("MatchesX509", func(t *testing.T) {
		// Encoding and parsing keys must be equivalent to the
		// crypto/x509 package.
		for range 100 {
			publicKey, _, err := ed25519.GenerateKey(nil)
			require.NoError(t, err)
			expectedPKIXPublicKey, err := x509.MarshalPKIXPublicKey(publicKey)
			require.NoError(t, err)

			pkixPublicKey := crypto.MarshalPKIXEd25519PublicKey(publicKey)
			require.Equal(t, expectedPKIXPublicKey, pkixPublicKey)

			parsedPublicKey, err := crypto.ParsePKIXEd25519PublicKey(pkixPublicKey)
			require.NoError(t, err)
			require.Equal(t, publicKey, parsedPublicKey)
		}
	})

	t.Run("InvalidPublicKey", func(t *testing.T) {
		// Keys not in canonical form are processed by
		// crypto/x509, which rejects them.
		_, err := crypto.ParsePKIXEd25519PublicKey([]byte("Hello"))
		testutil.RequirePrefixedStatus(t, status.Error(codes.InvalidArgument, "Invalid PKIX public key"), err)
	})

	t.Run("NotEd25519", func(t *testing.T) {
		_, err := crypto.ParsePKIXEd25519PublicKey([]byte{
			0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x03, 0x21, 0x00,
			0xde, 0x9e, 0xdb, 0x7d, 0x7b, 0x7d, 0xc1, 0xb4, 0xd3, 0x5b, 0x61, 0xc2, 0xec, 0xe4, 0x35, 0x37,
			0x3f, 0x83, 0x43, 0xc8, 0x5b, 0x78, 0x67, 0x4d, 0xad, 0xfc, 0x7e, 0x14, 0x6f, 0x88, 0x2b, 0x4f,
		})
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Public key is not of type Ed25519"), err)
	})
}
