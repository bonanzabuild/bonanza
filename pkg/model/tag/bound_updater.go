package tag

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"

	"github.com/buildbarn/bb-storage/pkg/clock"
)

// BoundUpdater can be used to update references that are associated
// with tags. It differs from Updater in pkg/storage/tag as follows:
//
//   - It is bound to a specific storage namespace.
//   - It is bound to a given private key. The caller only needs to
//     provide the key's hash.
//   - The timestamp embedded in the tag's value will also be set to the
//     current time of day.
//   - References can be of an arbitrary type, instead of just
//     object.LocalReference as contained in tag.SignedValue.
type BoundUpdater[TReference any] interface {
	// UpdateTag writes a value without an epoch. If the tag is
	// written multiple times, storage keeps the value having the
	// highest timestamp.
	UpdateTag(ctx context.Context, keyHash [sha256.Size]byte, reference TReference) error

	// UpdateResultTag writes a value having epoch zero. If the tag
	// is written multiple times, storage keeps the value having the
	// lowest timestamp, unless a value without an epoch is stored.
	// See bonanza.storage.tag.Value.epoch.
	//
	// Once storage has processed the write, the reference of the
	// value that storage kept is passed to the receiver. It differs
	// from the provided reference if another value was preferred.
	// The receiver is also told whether the value that storage kept
	// was written as a result, as opposed to a value without an
	// epoch, which is preferred over any result.
	//
	// Values written through the same ResultTimestamp all have the
	// timestamp that is taken when the first of them is sent to
	// storage. Callers use this to give the graphlet and value of a
	// key the same timestamp, so that if multiple builds write them,
	// storage keeps the graphlet and value of the same build.
	UpdateResultTag(ctx context.Context, keyHash [sha256.Size]byte, reference TReference, timestamp *ResultTimestamp, receiver ResultTagReceiver[TReference]) error
}

// ResultTimestamp is the timestamp of a set of values written through
// BoundUpdater.UpdateResultTag(). It is taken from a clock when the
// first value is sent to storage. The zero value is ready for use.
type ResultTimestamp struct {
	once      sync.Once
	timestamp time.Time
}

// Get returns the timestamp, taking it from the clock if this is the
// first call.
func (rt *ResultTimestamp) Get(clock clock.Clock) time.Time {
	rt.once.Do(func() {
		rt.timestamp = clock.Now()
	})
	return rt.timestamp
}

// ResultTagReceiver is called by BoundUpdater.UpdateResultTag() to
// report the reference of the value that storage kept, and whether
// that value was written as a result. If storage rejected the value
// (e.g., because its timestamp lies too far in the future), err is set
// instead. It must not block.
type ResultTagReceiver[TReference any] func(kept TReference, keptIsResult bool, err error)
