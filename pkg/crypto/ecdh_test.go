package crypto_test

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"testing"

	"bonanza.build/pkg/crypto"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPublicKeyToECDHPublicKey(t *testing.T) {
	t.Run("Ed25519", func(t *testing.T) {
		// Converting an Ed25519 public key must yield the same
		// key as converting the corresponding private key.
		publicKey, privateKey, err := ed25519.GenerateKey(nil)
		require.NoError(t, err)
		pkcs8PrivateKey, err := x509.MarshalPKCS8PrivateKey(privateKey)
		require.NoError(t, err)
		ecdhPrivateKey, err := crypto.ParsePKCS8ECDHPrivateKey(pkcs8PrivateKey)
		require.NoError(t, err)

		ecdhPublicKey, err := crypto.PublicKeyToECDHPublicKey(publicKey)
		require.NoError(t, err)
		require.Equal(t, ecdhPrivateKey.PublicKey(), ecdhPublicKey)
	})

	t.Run("Ed25519SmallOrder", func(t *testing.T) {
		for _, publicKey := range []string{
			// Order 1, 2, 4 and 8.
			"0100000000000000000000000000000000000000000000000000000000000000",
			"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
			"0000000000000000000000000000000000000000000000000000000000000000",
			"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
			// Non-canonical encoding of the point of order 1.
			"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		} {
			_, err := crypto.PublicKeyToECDHPublicKey(ed25519.PublicKey(newRawPublicKey(t, publicKey)))
			testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Public key has a small order"), err)
		}
	})
	t.Run("X25519", func(t *testing.T) {
		privateKey, err := ecdh.X25519().GenerateKey(rand.Reader)
		require.NoError(t, err)
		publicKey, err := crypto.PublicKeyToECDHPublicKey(privateKey.PublicKey())
		require.NoError(t, err)
		require.Equal(t, privateKey.PublicKey(), publicKey)

		// X25519 also accepts keys that are on the quadratic
		// twist of the curve, such as u = 2.
		twistPublicKey, err := ecdh.X25519().NewPublicKey(newRawPublicKey(t, "0200000000000000000000000000000000000000000000000000000000000000"))
		require.NoError(t, err)
		publicKey, err = crypto.PublicKeyToECDHPublicKey(twistPublicKey)
		require.NoError(t, err)
		require.Equal(t, twistPublicKey, publicKey)
	})

	t.Run("X25519SmallOrder", func(t *testing.T) {
		for _, publicKey := range []string{
			// u = 0 (order 2), u = 1 (order 4) and
			// u = -1 (order 4, on the twist).
			"0000000000000000000000000000000000000000000000000000000000000000",
			"0100000000000000000000000000000000000000000000000000000000000000",
			"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
			// Order 8.
			"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
			"5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
			// Non-canonical encodings of u = 0 and u = 1,
			// and of u = 0 with the unused top bit set.
			"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
			"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
			"0000000000000000000000000000000000000000000000000000000000000080",
		} {
			x25519PublicKey, err := ecdh.X25519().NewPublicKey(newRawPublicKey(t, publicKey))
			require.NoError(t, err)
			pkixPublicKey, err := x509.MarshalPKIXPublicKey(x25519PublicKey)
			require.NoError(t, err)
			_, err = crypto.ParsePKIXECDHPublicKey(pkixPublicKey)
			testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Invalid X25519 public key: crypto/ecdh: bad X25519 remote ECDH input: low order point"), err)
		}
	})

	t.Run("P256", func(t *testing.T) {
		privateKey, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		publicKey, err := crypto.PublicKeyToECDHPublicKey(privateKey.PublicKey())
		require.NoError(t, err)
		require.Equal(t, privateKey.PublicKey(), publicKey)
	})
}
