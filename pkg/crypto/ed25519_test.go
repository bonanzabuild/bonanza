package crypto_test

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"testing"

	"bonanza.build/pkg/crypto"

	"filippo.io/edwards25519"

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

	t.Run("SmallOrder", func(t *testing.T) {
		// Signatures for keys of small order can be forged
		// without knowing a private key, so all eight points of
		// small order must be rejected. The point below has
		// order 8, so its multiples are all of them.
		var torsion edwards25519.Point
		_, err := torsion.SetBytes(newRawPublicKey(t, "26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05"))
		require.NoError(t, err)
		point := edwards25519.NewIdentityPoint()
		seen := map[string]struct{}{}
		for range 8 {
			publicKey := point.Bytes()
			seen[string(publicKey)] = struct{}{}
			_, err := crypto.ParsePKIXEd25519PublicKey(crypto.MarshalPKIXEd25519PublicKey(publicKey))
			testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Public key has a small order"), err)
			point.Add(point, &torsion)
		}
		require.Len(t, seen, 8)
		require.Equal(t, 1, point.Equal(edwards25519.NewIdentityPoint()))
	})

	t.Run("SmallOrderTrailingElement", func(t *testing.T) {
		// crypto/x509 accepts trailing elements, such as the
		// ASN.1 NULL below. Keys that it parses must be checked
		// as well.
		_, err := crypto.ParsePKIXEd25519PublicKey([]byte{
			0x30, 0x2c, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00,
			0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			0x05, 0x00,
		})
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Public key has a small order"), err)
	})

	t.Run("Vectors", func(t *testing.T) {
		smallOrder := status.Error(codes.InvalidArgument, "Public key has a small order")
		notOnCurve := status.Error(codes.InvalidArgument, "Invalid Ed25519 public key: edwards25519: invalid point encoding")
		for name, tc := range map[string]struct {
			publicKey string
			err       error
		}{
			"Order1":  {"0100000000000000000000000000000000000000000000000000000000000000", smallOrder},
			"Order2":  {"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", smallOrder},
			"Order4a": {"0000000000000000000000000000000000000000000000000000000000000000", smallOrder},
			"Order4b": {"0000000000000000000000000000000000000000000000000000000000000080", smallOrder},
			"Order8a": {"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05", smallOrder},
			"Order8b": {"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85", smallOrder},
			"Order8c": {"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a", smallOrder},
			"Order8d": {"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa", smallOrder},

			// Non-canonical encodings of points of small
			// order, where the sign of x is set even though
			// x is zero, or y is at least p = 2^255-19.
			"Order1NegativeZero":          {"0100000000000000000000000000000000000000000000000000000000000080", smallOrder},
			"Order2NegativeZero":          {"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", smallOrder},
			"Order1Unreduced":             {"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", smallOrder},
			"Order1UnreducedNegativeZero": {"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", smallOrder},
			"Order4aUnreduced":            {"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", smallOrder},
			"Order4bUnreduced":            {"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", smallOrder},

			// Like crypto/ed25519, permit non-canonical
			// encodings of other points.
			"Unreduced": {"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", nil},

			"NotOnCurve": {"0200000000000000000000000000000000000000000000000000000000000000", notOnCurve},
			// Public key of RFC 8032, section 7.1, test 1.
			"Valid": {"d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a", nil},
		} {
			t.Run(name, func(t *testing.T) {
				rawPublicKey := newRawPublicKey(t, tc.publicKey)
				publicKey, err := crypto.ParsePKIXEd25519PublicKey(crypto.MarshalPKIXEd25519PublicKey(rawPublicKey))
				if tc.err == nil {
					require.NoError(t, err)
					require.Equal(t, ed25519.PublicKey(rawPublicKey), publicKey)
				} else {
					testutil.RequireEqualStatus(t, tc.err, err)
				}

				// The expected outcome must agree with
				// adding the point to itself, without
				// relying on MultByCofactor().
				var point edwards25519.Point
				if _, err := point.SetBytes(rawPublicKey); err != nil {
					require.Equal(t, notOnCurve, tc.err)
					return
				}
				sum := edwards25519.NewIdentityPoint()
				for range 8 {
					sum.Add(sum, &point)
				}
				require.Equal(t, tc.err == smallOrder, sum.Equal(edwards25519.NewIdentityPoint()) == 1)
			})
		}
	})
}

func newRawPublicKey(t *testing.T, publicKey string) []byte {
	rawPublicKey, err := hex.DecodeString(publicKey)
	require.NoError(t, err)
	return rawPublicKey
}
