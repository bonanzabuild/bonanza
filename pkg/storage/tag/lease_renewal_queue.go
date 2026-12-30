package tag

import (
	"bonanza.build/pkg/storage/object"
)

// LeaseRenewalPriority indicates whether the lease of a tag should be
// renewed without anything waiting for this to complete. Leases having
// a higher priority should be renewed before ones having a lower one.
type LeaseRenewalPriority int

const (
	// LeaseRenewalNotDue indicates that the lease does not need to
	// be renewed.
	LeaseRenewalNotDue LeaseRenewalPriority = iota
	// LeaseRenewalDue indicates that the lease should be renewed,
	// because objects are at risk of being overwritten.
	LeaseRenewalDue
	// LeaseRenewalDegraded indicates that the graph is only complete
	// in one of the replicas of storage, because the lease in the
	// other replica has expired, or is about to.
	LeaseRenewalDegraded
	// LeaseRenewalDegradedAndDue indicates that the graph is only
	// complete in one of the replicas of storage, and that objects
	// in that replica are at risk of being overwritten.
	LeaseRenewalDegradedAndDue
)

// LeaseRenewalQueue is a queue of tags whose leases are due for
// renewal, without anything waiting for this to complete. Renewal is
// performed at a later point in time, in order of decreasing priority.
//
// Implementations are permitted to drop requests, as leases that still
// need to be renewed are detected the next time the tag is resolved.
type LeaseRenewalQueue[TNamespace any] interface {
	EnqueueLeaseRenewal(namespace TNamespace, key Key, signedValue SignedValue, priority LeaseRenewalPriority)
}

// LeaseRenewalQueueForTesting is an instantiated version of
// LeaseRenewalQueue, which may be used for generating mocks to be used
// by tests.
type LeaseRenewalQueueForTesting LeaseRenewalQueue[object.Namespace]
