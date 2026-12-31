package local_test

import (
	"crypto/ed25519"
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"

	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/tag"
	tag_local "bonanza.build/pkg/storage/tag/local"

	"github.com/buildbarn/bb-storage/pkg/blockdevice"
	"github.com/buildbarn/bb-storage/pkg/lossymap"
	"github.com/stretchr/testify/require"
)

func newBlockDeviceBackedTagRecordArray(t *testing.T, recordCount int) lossymap.RecordArray[tag.Key, tag_local.ValueWithLease, struct{}] {
	blockDevice, _, _, err := blockdevice.NewBlockDeviceFromFile(
		filepath.Join(t.TempDir(), "tags"),
		recordCount*tag_local.TagRecordArrayFactory.GetBlockDeviceBackedRecordSize(),
		/* zeroInitialize = */ true,
	)
	require.NoError(t, err)
	// Windows doesn't allow files that are still mapped to be
	// removed along with the temporary directory.
	t.Cleanup(func() { require.NoError(t, blockDevice.Close()) })
	return tag_local.NewBlockDeviceBackedReferenceTagRecordArray(blockDevice)
}

func TestBlockDeviceBackedReferenceTagRecordArray(t *testing.T) {
	t.Run("EmptyRecord", func(t *testing.T) {
		// Zero-initialized records must not be returned.
		_, err := newBlockDeviceBackedTagRecordArray(t, 1).Get(0, struct{}{})
		require.Equal(t, lossymap.ErrRecordInvalidOrExpired, err)
	})

	t.Run("RoundTrip", func(t *testing.T) {
		recordArray := newBlockDeviceBackedTagRecordArray(t, 1)
		publicKey, privateKey, err := ed25519.GenerateKey(nil)
		require.NoError(t, err)
		key := tag.Key{
			SignaturePublicKey: [ed25519.PublicKeySize]byte(publicKey),
			Hash:               [sha256.Size]byte{1},
		}
		value := tag.Value{
			Reference: object.MustNewSHA256V1LocalReference("1ef1272045cce7d38071c287742edf54ef0c016e78352d2bc8ba11691414c150", 99543, 7, 40, 375665),
			Timestamp: time.Unix(1762284528, 0),
		}
		signedValue, err := value.Sign(privateKey, key.Hash)
		require.NoError(t, err)
		record := lossymap.Record[tag.Key, tag_local.ValueWithLease]{
			RecordKey: lossymap.RecordKey[tag.Key]{Key: key, Attempt: 3},
			Value:     tag_local.ValueWithLease{SignedValue: signedValue.ToUnvalidated(), Lease: 42},
		}
		require.NoError(t, recordArray.Put(0, record, struct{}{}))

		got, err := recordArray.Get(0, struct{}{})
		require.NoError(t, err)
		require.Equal(t, record.RecordKey, got.RecordKey)
		require.True(t, signedValue.ToUnvalidated().Equal(got.Value.SignedValue))
		require.Equal(t, record.Value.Lease, got.Value.Lease)
	})
}
