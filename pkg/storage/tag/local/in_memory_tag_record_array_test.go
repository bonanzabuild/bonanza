package local_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"testing"
	"time"

	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/tag"
	tag_local "bonanza.build/pkg/storage/tag/local"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/lossymap"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestInMemoryTagRecordArrayZeroKey(t *testing.T) {
	// Records of in-memory maps that were never written are
	// zero-initialized. They must not be returned as tags, not
	// even for the all-zero key, which matches their key.
	tagsMap := lossymap.NewHashMap(
		tag_local.TagRecordArrayFactory.NewInMemoryRecordArray(16),
		func(k *lossymap.RecordKey[tag.Key]) uint64 { return uint64(k.Key.Hash[0]) + uint64(k.Attempt) },
		16,
		tag_local.CompareValuesWithLease,
		4,
		4,
		"test",
	)
	store := tag_local.NewStore(tagsMap, clock.SystemClock, func() time.Time { return time.Time{} })

	ctx := context.Background()
	var namespace object.Namespace
	_, _, err := store.ResolveTag(ctx, namespace, tag.Key{}, nil)
	require.Equal(t, codes.NotFound, status.Code(err))

	// Written records must still be found, both in their first
	// slot and after being displaced into a later one.
	_, privateKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	for i, timestamp := range []int64{1000, 2000} {
		key := tag.Key{Hash: [sha256.Size]byte{1}}
		value := tag.Value{
			Reference: object.MustNewSHA256V1LocalReference("1ef1272045cce7d38071c287742edf54ef0c016e78352d2bc8ba11691414c150", 99543, 7, 40, 375665),
			Timestamp: time.Unix(timestamp, 0),
		}
		if i > 0 {
			key.Hash[1] = 1
		}
		signedValue, err := value.Sign(privateKey, key.Hash)
		require.NoError(t, err)
		require.NoError(t, store.UpdateTag(ctx, namespace, key, signedValue, 1))
	}
	for _, hash1 := range []byte{0, 1} {
		_, _, err := store.ResolveTag(ctx, namespace, tag.Key{Hash: [sha256.Size]byte{1, hash1}}, nil)
		require.NoError(t, err)
	}
}
