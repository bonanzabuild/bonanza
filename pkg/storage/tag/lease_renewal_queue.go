package tag

import (
	"bonanza.build/pkg/storage/object"
)

// LeaseRenewalPriority indicates whether the lease of a tag whose graph
// is complete should be renewed proactively. Nothing needs to wait for
// this to complete.
type LeaseRenewalPriority int

const (
	// LeaseRenewalNotDue indicates that the lease does not need to
	// be renewed.
	LeaseRenewalNotDue LeaseRenewalPriority = iota
	// LeaseRenewalDue indicates that the lease is valid, but that
	// objects are at risk of being overwritten.
	LeaseRenewalDue
)

// LeaseRenewalQueue is a queue of tags whose leases are due for
// renewal, without anything waiting for this to complete. Renewal is
// performed at a later point in time.
//
// Implementations are permitted to drop requests, as leases that still
// need to be renewed are detected the next time the tag is resolved.
type LeaseRenewalQueue[TNamespace any] interface {
	EnqueueLeaseRenewal(namespace TNamespace, key Key, signedValue SignedValue)
}

// LeaseRenewalQueueForTesting is an instantiated version of
// LeaseRenewalQueue, which may be used for generating mocks to be used
// by tests.
type LeaseRenewalQueueForTesting LeaseRenewalQueue[object.Namespace]
