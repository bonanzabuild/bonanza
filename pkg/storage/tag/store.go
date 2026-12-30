package tag

import (
	"bonanza.build/pkg/storage/object"
)

// Store for tags, which is both accessible for reading (resolving) and
// writing (updating).
type Store[TNamespace, TSignedValue, TLease any] interface {
	Resolver[TNamespace, TSignedValue]
	Updater[TNamespace, TSignedValue, TLease]
}

// NewStore is a helper function for creating a Store that is backed by
// separate instances of Resolver and Updater.
func NewStore[TNamespace, TSignedValue, TLease any](resolver Resolver[TNamespace, TSignedValue], updater Updater[TNamespace, TSignedValue, TLease]) Store[TNamespace, TSignedValue, TLease] {
	return struct {
		Resolver[TNamespace, TSignedValue]
		Updater[TNamespace, TSignedValue, TLease]
	}{
		Resolver: resolver,
		Updater:  updater,
	}
}

// StoreForTesting is an instantiated version of Store, which may be
// used for generating mocks to be used by tests.
type StoreForTesting Store[object.Namespace, UnvalidatedSignedValue, any]
