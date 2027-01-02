package tag

import (
	"context"

	"bonanza.build/pkg/storage/object"
)

// Updater of tags in storage. Tags can be used to assign a stable
// identifier to an object. TSignedValue is SignedValue for updaters
// that require the signatures of the values they store to have been
// validated, and UnvalidatedSignedValue otherwise.
type Updater[TNamespace, TSignedValue, TLease any] interface {
	UpdateTag(ctx context.Context, namespace TNamespace, key Key, value TSignedValue, lease TLease) error
}

// UpdaterForTesting is an instantiated version of Updater, which may be
// used for generating mocks to be used by tests.
type UpdaterForTesting Updater[object.Namespace, UnvalidatedSignedValue, any]
