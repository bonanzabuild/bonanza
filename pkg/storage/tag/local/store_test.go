package local_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"testing"
	"time"

	"bonanza.build/pkg/storage/object"
	object_flatbacked "bonanza.build/pkg/storage/object/flatbacked"
	"bonanza.build/pkg/storage/tag"
	tag_local "bonanza.build/pkg/storage/tag/local"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/lossymap"
	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// newSignedValue signs a value for a key, using a newly generated
// private key.
func newSignedValue(t *testing.T, keyHash [sha256.Size]byte, value tag.Value) (tag.Key, tag.SignedValue) {
	publicKey, privateKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	signedValue, err := value.Sign(privateKey, keyHash)
	require.NoError(t, err)
	return tag.Key{
		SignaturePublicKey: [ed25519.PublicKeySize]byte(publicKey),
		Hash:               keyHash,
	}, signedValue
}

func TestStoreLeaseClockSkew(t *testing.T) {
	// Leases of tags are computed by the storage shard holding
	// the object the tag references. If that shard's clock is
	// ahead, leases may lie in the future. These must be capped
	// to the current time, as received watermarks are capped in
	// the same way. Otherwise the tag could remain complete after
	// the watermark has been raised to the current time.
	tagsMap := lossymap.NewHashMap(
		tag_local.TagRecordArrayFactory.NewInMemoryRecordArray(16),
		func(k *lossymap.RecordKey[tag.Key]) uint64 { return uint64(k.Key.Hash[0]) + uint64(k.Attempt) },
		16,
		tag_local.CompareValuesWithLease,
		4,
		4,
		"test",
	)
	var watermark time.Time
	store := tag_local.NewStore(tagsMap, clock.SystemClock, func() time.Time { return watermark })

	ctx := context.Background()
	var namespace object.Namespace
	key, signedValue := newSignedValue(t, [...]byte{1, 31: 0}, tag.Value{Timestamp: time.Unix(1000, 0)})

	futureLease := object_flatbacked.NewLeaseFromTime(time.Now().Add(time.Hour))
	require.NoError(t, store.UpdateTag(ctx, namespace, key, signedValue, futureLease))

	// With a watermark well in the past, the tag is complete.
	watermark = time.Now().Add(-time.Hour)
	_, complete, err := store.ResolveTag(ctx, namespace, key, nil)
	require.NoError(t, err)
	require.True(t, complete)

	// Once the watermark is raised to the current time, the tag
	// must no longer be complete, even though the lease that was
	// provided lies in the future.
	watermark = time.Now().Add(time.Second)
	_, complete, err = store.ResolveTag(ctx, namespace, key, nil)
	require.NoError(t, err)
	require.False(t, complete)
}

func TestStoreLeaseRenewal(t *testing.T) {
	// Renewing the lease of a tag stores the same signed value with
	// a newer lease. That must replace the existing record, even
	// though the timestamp of the value is unchanged. Otherwise the
	// tag remains incomplete, and every subsequent resolution renews
	// its lease again.
	tagsMap := lossymap.NewHashMap(
		tag_local.TagRecordArrayFactory.NewInMemoryRecordArray(16),
		func(k *lossymap.RecordKey[tag.Key]) uint64 { return uint64(k.Key.Hash[0]) + uint64(k.Attempt) },
		16,
		tag_local.CompareValuesWithLease,
		4,
		4,
		"test",
	)
	now := time.Now()
	cutoff := now.Add(-time.Hour)
	store := tag_local.NewStore(tagsMap, clock.SystemClock, func() time.Time { return cutoff })
	oldLease := object_flatbacked.NewLeaseFromTime(now.Add(-90 * time.Minute))
	newLease := object_flatbacked.NewLeaseFromTime(now.Add(-time.Minute))

	ctx := context.Background()
	var namespace object.Namespace
	key, signedValue := newSignedValue(t, [...]byte{1, 31: 0}, tag.Value{Timestamp: time.Unix(900, 0)})

	// A lease below the renewal cutoff is incomplete.
	require.NoError(t, store.UpdateTag(ctx, namespace, key, signedValue, oldLease))
	_, complete, err := store.ResolveTag(ctx, namespace, key, nil)
	require.NoError(t, err)
	require.False(t, complete)

	// After renewing the lease, the tag is complete.
	require.NoError(t, store.UpdateTag(ctx, namespace, key, signedValue, newLease))
	_, complete, err = store.ResolveTag(ctx, namespace, key, nil)
	require.NoError(t, err)
	require.True(t, complete)

	// A record with an older lease for the same value must not
	// replace it.
	require.NoError(t, store.UpdateTag(ctx, namespace, key, signedValue, oldLease))
	_, complete, err = store.ResolveTag(ctx, namespace, key, nil)
	require.NoError(t, err)
	require.True(t, complete)
}

func TestStoreSignatureValidation(t *testing.T) {
	// Records are only validated when they are returned by the
	// store, so that records of other keys encountered while
	// probing are not validated.
	recordArray := newBlockDeviceBackedTagRecordArray(t, 2)
	tagsMap := lossymap.NewHashMap(
		recordArray,
		func(k *lossymap.RecordKey[tag.Key]) uint64 { return uint64(k.Key.Hash[0]) + uint64(k.Attempt) },
		2,
		tag_local.CompareValuesWithLease,
		2,
		2,
		"test",
	)
	store := tag_local.NewStore(tagsMap, clock.SystemClock, func() time.Time { return time.Time{} })

	ctx := context.Background()
	var namespace object.Namespace
	reference := object.MustNewSHA256V1LocalReference("1ef1272045cce7d38071c287742edf54ef0c016e78352d2bc8ba11691414c150", 99543, 7, 40, 375665)
	key, signedValue := newSignedValue(t, [...]byte{1, 31: 0}, tag.Value{Reference: reference, Timestamp: time.Unix(1000, 0)})
	otherKey, otherSignedValue := newSignedValue(t, [...]byte{2, 31: 0}, tag.Value{Reference: reference, Timestamp: time.Unix(1000, 0)})
	badSignature := *otherSignedValue.GetSignature()
	badSignature[0] ^= 1

	// With the hasher above, the first attempt for key is the slot
	// of otherKey, and vice versa. The record of otherKey is corrupt.
	require.NoError(t, recordArray.Put(1, lossymap.Record[tag.Key, tag_local.ValueWithLease]{
		RecordKey: lossymap.RecordKey[tag.Key]{Key: otherKey, Attempt: 1},
		Value: tag_local.ValueWithLease{
			SignedValue: tag.NewUnvalidatedSignedValue(otherSignedValue.GetValue(), badSignature),
			Lease:       1,
		},
	}, struct{}{}))
	require.NoError(t, recordArray.Put(0, lossymap.Record[tag.Key, tag_local.ValueWithLease]{
		RecordKey: lossymap.RecordKey[tag.Key]{Key: key, Attempt: 1},
		Value:     tag_local.ValueWithLease{SignedValue: signedValue.ToUnvalidated(), Lease: 1},
	}, struct{}{}))

	t.Run("InvalidRecordOfOtherKey", func(t *testing.T) {
		// A corrupt record of another key that is encountered
		// while probing must not hide the record that is
		// looked up.
		got, _, err := store.ResolveTag(ctx, namespace, key, nil)
		require.NoError(t, err)
		require.True(t, signedValue.Equal(got))
	})

	t.Run("InvalidRecordOfLookedUpKey", func(t *testing.T) {
		// Records of the key that is looked up must have a
		// valid signature.
		_, _, err := store.ResolveTag(ctx, namespace, otherKey, nil)
		testutil.RequireEqualStatus(t, status.Error(codes.NotFound, "Stored tag is invalid: Invalid signature"), err)
	})
}
