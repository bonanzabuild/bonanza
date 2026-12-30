package mirrored_test

import (
	"cmp"
	"context"
	"sync"
	"testing"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"
	object_flatbacked "bonanza.build/pkg/storage/object/flatbacked"
	object_local "bonanza.build/pkg/storage/object/local"
	object_mirrored "bonanza.build/pkg/storage/object/mirrored"
	object_namespacemapping "bonanza.build/pkg/storage/object/namespacemapping"
	"bonanza.build/pkg/storage/tag"
	"bonanza.build/pkg/storage/tag/leaserenewing"
	tag_local "bonanza.build/pkg/storage/tag/local"
	"bonanza.build/pkg/storage/tag/mirrored"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/lossymap"
	"github.com/buildbarn/bb-storage/pkg/random"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.uber.org/mock/gomock"
)

// recoveryTestReplica is a replica consisting of a single storage shard
// that stores all of its data in memory.
type recoveryTestReplica struct {
	object.Store[object.GlobalReference, object_flatbacked.Lease]
	tagStore         tag.Store[object.Namespace, object_flatbacked.Lease]
	localObjectStore object_local.Store
	lostObjects      map[object.FlatReference]struct{}
}

func newRecoveryTestReplica(clock clock.Clock) *recoveryTestReplica {
	const capacityBytes = 1 << 20
	r := &recoveryTestReplica{
		lostObjects: map[object.FlatReference]struct{}{},
	}
	getLeaseCutoffs := func() object.LeaseCutoffs { return r.localObjectStore.GetLeaseCutoffs() }
	r.localObjectStore = object_local.NewStore(
		&sync.RWMutex{},
		lossymap.NewHashMap(
			object_local.NewInMemoryReferenceLocationRecordArray(1024),
			func(k *lossymap.RecordKey[object.FlatReference]) uint64 {
				return uint64(k.Key.GetRawFlatReference()[0]) + uint64(k.Attempt)
			},
			1024,
			func(a, b *uint64) int { return cmp.Compare(*a, *b) },
			/* maximumGetAttempts = */ 16,
			/* maximumPutAttempts = */ 64,
			"test",
		),
		object_local.NewInMemoryLocationBlobMap(capacityBytes),
		object_local.NewVolatileEpochList(
			capacityBytes,
			random.NewFastSingleThreadedGenerator(),
			&object_local.LeaseTrackingConfiguration{Clock: clock},
		),
		/* currentRegionSizeBytes = */ capacityBytes/4,
		/* newRegionSizeBytes = */ capacityBytes/2,
		getLeaseCutoffs,
		object_local.UnlimitedLeaseRefreshBudget,
	)
	flatBackedStore := object_flatbacked.NewStore(
		losingStore{Store: r.localObjectStore, lostObjects: r.lostObjects},
		clock,
		getLeaseCutoffs,
		lossymap.NewHashMap(
			object_flatbacked.LeaseRecordArrayFactory.NewInMemoryRecordArray(1024),
			func(k *lossymap.RecordKey[object.LocalReference]) uint64 {
				return uint64(k.Key.GetRawReference()[0]) + uint64(k.Attempt)
			},
			1024,
			func(a, b *object_flatbacked.Lease) int { return cmp.Compare(*a, *b) },
			/* maximumGetAttempts = */ 16,
			/* maximumPutAttempts = */ 64,
			"test",
		),
	)
	r.Store = object.NewStore(
		object_namespacemapping.NewNamespaceRemovingDownloader[object.GlobalReference](flatBackedStore),
		object_namespacemapping.NewNamespaceRemovingUploader[object.GlobalReference](flatBackedStore),
	)
	r.tagStore = tag_local.NewStore(
		lossymap.NewHashMap(
			tag_local.TagRecordArrayFactory.NewInMemoryRecordArray(16),
			func(k *lossymap.RecordKey[tag.Key]) uint64 { return uint64(k.Key.Hash[0]) + uint64(k.Attempt) },
			16,
			tag_local.CompareValuesWithLease,
			/* maximumGetAttempts = */ 4,
			/* maximumPutAttempts = */ 4,
			"test",
		),
		clock,
		getLeaseCutoffs,
	)
	return r
}

// kill mimics the storage shard being killed and restarted immediately.
// Objects that were written shortly before are lost, and leases of all
// of the others are no longer valid. Tags are still present.
func (r *recoveryTestReplica) kill(lostObjects ...object.LocalReference) {
	for _, reference := range lostObjects {
		r.lostObjects[reference.Flatten()] = struct{}{}
	}
	r.localObjectStore.InvalidateLeases()
}

func (r *recoveryTestReplica) getWrittenBytes() uint64 {
	return r.localObjectStore.GetLeaseTrackingStatistics().MaximumLocation
}

// losingStore is a decorator for the local object store that hides
// objects that were lost, until they are written once again.
type losingStore struct {
	object_local.Store
	lostObjects map[object.FlatReference]struct{}
}

func (s losingStore) DownloadObject(ctx context.Context, reference object.FlatReference) (*object.Contents, error) {
	if _, ok := s.lostObjects[reference]; ok {
		return nil, status.Error(codes.NotFound, "Object was lost")
	}
	return s.Store.DownloadObject(ctx, reference)
}

func (s losingStore) UploadObject(ctx context.Context, reference object.FlatReference, contents *object.Contents, childrenLeases []time.Time, wantContentsIfIncomplete, renewLeases bool) (object.UploadObjectResult[time.Time], error) {
	if _, ok := s.lostObjects[reference]; ok {
		if contents == nil {
			return object.UploadObjectMissing[time.Time]{}, nil
		}
		delete(s.lostObjects, reference)
	}
	return s.Store.UploadObject(ctx, reference, contents, childrenLeases, wantContentsIfIncomplete, renewLeases)
}

func TestRecovery(t *testing.T) {
	// If a storage shard is killed, all leases handed out by its
	// replica become invalid. Clients should be able to keep on
	// using tags that are complete in the other replica, while the
	// replica is being repaired in the background.
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	now := time.Unix(1000, 0)
	clock := NewMockClock(ctrl)
	clock.EXPECT().Now().DoAndReturn(func() time.Time { return now }).AnyTimes()
	replicaA := newRecoveryTestReplica(clock)
	replicaB := newRecoveryTestReplica(clock)

	// Decorate the replicas in the same way as storage frontends.
	type lease = object_mirrored.Lease[object_flatbacked.Lease, object_flatbacked.Lease]
	objectDownloader := object_mirrored.NewDownloader(replicaA, replicaB, util.DefaultErrorLogger)
	objectUploader := object_mirrored.NewUploader(replicaA, replicaB)
	tagStore := tag.NewStore(
		mirrored.NewResolver(replicaA.tagStore, replicaB.tagStore),
		mirrored.NewUpdater(replicaA.tagStore, replicaB.tagStore),
	)
	newGraphRenewer := func(renewLeases bool) *leaserenewing.GraphRenewer[object.GlobalReference, lease] {
		return leaserenewing.NewGraphRenewer(
			objectUploader,
			semaphore.NewWeighted(1),
			object.NewLimit(object_pb.Limit_builder{Count: 10, SizeBytes: 1 << 20}.Build()),
			renewLeases,
		)
	}
	graphRenewer := newGraphRenewer(false)
	backgroundGraphRenewer := newGraphRenewer(true)
	backgroundRenewer := leaserenewing.NewBackgroundRenewer[object.Namespace](
		tagStore,
		backgroundGraphRenewer,
		clock,
		util.DefaultErrorLogger,
		/* maximumTagsCount = */ 10,
		/* retryInterval = */ time.Minute,
	)
	resolver := leaserenewing.NewResolver(tagStore, graphRenewer, backgroundRenewer, clock)

	// Upload a graph consisting of a parent object with two
	// children, and create a tag referring to it. Outgoing
	// references need to be sorted by hash.
	namespace := util.Must(object.NewNamespace(object_pb.Namespace_builder{
		InstanceName:    "hello/world",
		ReferenceFormat: object_pb.ReferenceFormat_SHA256_V1,
	}.Build()))
	uploadObject := func(contents *object.Contents, childrenLeases []lease) lease {
		result, err := objectUploader.UploadObject(
			ctx,
			namespace.WithLocalReference(contents.GetLocalReference()),
			contents,
			childrenLeases,
			/* wantContentsIfIncomplete = */ false,
			/* renewLeases = */ false,
		)
		require.NoError(t, err)
		return result.(object.UploadObjectComplete[lease]).Lease
	}
	child1 := object.MustNewContents(object_pb.ReferenceFormat_SHA256_V1, nil, []byte("Child 1"))
	child2 := object.MustNewContents(object_pb.ReferenceFormat_SHA256_V1, nil, []byte("Child 2"))
	root := object.MustNewContents(
		object_pb.ReferenceFormat_SHA256_V1,
		[]object.LocalReference{child2.GetLocalReference(), child1.GetLocalReference()},
		[]byte("Root"),
	)
	totalSizeBytes := uint64(len(child1.GetFullData()) + len(child2.GetFullData()) + len(root.GetFullData()))
	rootLease := uploadObject(root, []lease{uploadObject(child2, nil), uploadObject(child1, nil)})
	key := tag.Key{Hash: [...]byte{1, 31: 0}}
	signedValue := tag.SignedValue{
		Value: tag.Value{
			Reference: root.GetLocalReference(),
			Timestamp: now,
		},
	}
	require.NoError(t, tagStore.UpdateTag(ctx, namespace, key, signedValue, rootLease))

	requireResolved := func(expectedPriority tag.LeaseRenewalPriority) {
		actualSignedValue, complete, leaseRenewalPriority, err := resolver.ResolveTag(ctx, namespace, key, nil)
		require.NoError(t, err)
		require.Equal(t, signedValue, actualSignedValue)
		require.True(t, complete)
		require.Equal(t, expectedPriority, leaseRenewalPriority)
	}
	requireCompleteInReplica := func(expected bool, r *recoveryTestReplica) {
		_, complete, _, err := r.tagStore.ResolveTag(ctx, namespace, key, nil)
		require.NoError(t, err)
		require.Equal(t, expected, complete)
	}
	requireResolved(tag.LeaseRenewalNotDue)

	// Kill replica A. The tag should still be complete. As nothing
	// calls graphRenewer.ProcessSingleObject(), this would hang if
	// it were to depend on leases being renewed.
	now = now.Add(time.Hour)
	replicaA.kill(child1.GetLocalReference())
	requireCompleteInReplica(false, replicaA)
	requireResolved(tag.LeaseRenewalDegraded)
	requireCompleteInReplica(false, replicaA)

	// Repair replica A in the background. Objects that are still
	// present need to be rewritten to obtain a new lease, while the
	// one that was lost needs to be copied from replica B. Replica
	// B should not be written to.
	writtenBytesA, writtenBytesB := replicaA.getWrittenBytes(), replicaB.getWrittenBytes()
	go func() {
		for backgroundGraphRenewer.ProcessSingleObject(ctx) {
		}
	}()
	require.True(t, backgroundRenewer.ProcessSingleTag(ctx))
	requireCompleteInReplica(true, replicaA)
	requireResolved(tag.LeaseRenewalNotDue)
	require.Equal(t, writtenBytesA+totalSizeBytes, replicaA.getWrittenBytes())
	require.Equal(t, writtenBytesB, replicaB.getWrittenBytes())
	for _, contents := range []*object.Contents{child1, child2, root} {
		downloadedContents, err := replicaA.DownloadObject(ctx, namespace.WithLocalReference(contents.GetLocalReference()))
		require.NoError(t, err)
		require.Equal(t, contents.GetFullData(), downloadedContents.GetFullData())
	}

	// Now that redundancy has been restored, it should be possible
	// for replica B to be killed. Clients should be able to read all
	// objects, regardless of the replica that is accessed first.
	now = now.Add(time.Hour)
	replicaB.kill(root.GetLocalReference())
	requireResolved(tag.LeaseRenewalDegraded)
	for range 2 {
		for _, contents := range []*object.Contents{root, child1, child2} {
			downloadedContents, err := objectDownloader.DownloadObject(ctx, namespace.WithLocalReference(contents.GetLocalReference()))
			require.NoError(t, err)
			require.Equal(t, contents.GetFullData(), downloadedContents.GetFullData())
		}
	}

	// If replica A is killed before replica B is repaired, clients
	// need to wait for the leases to be renewed in both replicas.
	replicaA.kill(child2.GetLocalReference())
	requireCompleteInReplica(false, replicaA)
	requireCompleteInReplica(false, replicaB)
	now = now.Add(time.Hour)
	go func() {
		for graphRenewer.ProcessSingleObject(ctx) {
		}
	}()
	requireResolved(tag.LeaseRenewalNotDue)
	requireCompleteInReplica(true, replicaA)
	requireCompleteInReplica(true, replicaB)
}
