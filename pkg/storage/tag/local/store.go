package local

import (
	"cmp"
	"context"
	"sync"
	"time"

	"bonanza.build/pkg/storage/object"
	object_flatbacked "bonanza.build/pkg/storage/object/flatbacked"
	"bonanza.build/pkg/storage/tag"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/lossymap"
	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
)

type store struct {
	clock                 clock.Clock
	getLeaseRenewalCutoff func() time.Time

	lock    sync.RWMutex
	tagsMap lossymap.Map[tag.Key, ValueWithLease, struct{}]
}

// ValueWithLease contains all of the properties of a tag that are
// tracked by the local storage backend.
//
// Signatures are only validated when a tag is returned by the store,
// so that records of other keys that maps encounter while probing are
// not validated. Maps of tags may thus contain records with invalid
// signatures, such as ones that were corrupted on disk.
//
// TODO: A corrupted record whose timestamp is newer than that of
// subsequent updates of the same key is never overwritten, causing the
// tag to remain absent.
type ValueWithLease struct {
	SignedValue tag.UnvalidatedSignedValue
	Lease       object_flatbacked.Lease
}

// CompareValuesWithLease is the value comparator that should be used
// for maps of tags. Tags pointing to newer values are preferred. For
// tags with the same timestamp, the one with the newer lease is
// preferred. Without the latter, renewing the lease of a tag, which
// stores the same signed value with a newer lease, would be discarded,
// causing every subsequent resolution of the tag to renew it again.
func CompareValuesWithLease(a, b *ValueWithLease) int {
	if c := a.SignedValue.GetValue().Timestamp.Compare(b.SignedValue.GetValue().Timestamp); c != 0 {
		return c
	}
	return cmp.Compare(a.Lease, b.Lease)
}

// NewStore creates a tag store that is backed by local disks.
//
// Tags are reported as being complete if the lease of the object they
// reference is at or above the cutoff returned by
// getLeaseRenewalCutoff. This cutoff must not be below the watermark
// of the cluster. Tags with leases below it are reported as being
// incomplete, so that the caller renews them before they expire.
func NewStore(tagsMap lossymap.Map[tag.Key, ValueWithLease, struct{}], clock clock.Clock, getLeaseRenewalCutoff func() time.Time) tag.Store[object.Namespace, tag.SignedValue, object_flatbacked.Lease] {
	return &store{
		clock:                 clock,
		getLeaseRenewalCutoff: getLeaseRenewalCutoff,
		tagsMap:               tagsMap,
	}
}

func (s *store) ResolveTag(ctx context.Context, namespace object.Namespace, key tag.Key, minimumTimestamp *time.Time) (tag.SignedValue, bool, error) {
	s.lock.RLock()
	valueWithLease, err := s.tagsMap.Get(key, struct{}{})
	s.lock.RUnlock()
	if err != nil {
		var badSignedValue tag.SignedValue
		return badSignedValue, false, err
	}
	signedValue, err := valueWithLease.SignedValue.Validate(key)
	if err != nil {
		var badSignedValue tag.SignedValue
		return badSignedValue, false, util.StatusWrapWithCode(err, codes.NotFound, "Stored tag is invalid")
	}
	leaseIncompleteCutoff := object_flatbacked.NewLeaseFromTime(s.getLeaseRenewalCutoff())
	return signedValue, valueWithLease.Lease != 0 && valueWithLease.Lease >= leaseIncompleteCutoff, nil
}

func (s *store) UpdateTag(ctx context.Context, namespace object.Namespace, key tag.Key, value tag.SignedValue, lease object_flatbacked.Lease) error {
	// Leases are computed by the storage shard holding the object
	// the tag references, based on its own clock. Prevent clock
	// skew from causing leases to remain valid for longer than
	// intended by capping them to the current time. Watermarks
	// received from other shards are capped in the same way.
	if leaseNow := object_flatbacked.NewLeaseFromTime(s.clock.Now()); lease > leaseNow {
		lease = leaseNow
	}

	s.lock.Lock()
	defer s.lock.Unlock()

	return s.tagsMap.Put(
		key,
		ValueWithLease{
			SignedValue: value.ToUnvalidated(),
			Lease:       lease,
		},
		struct{}{},
	)
}
