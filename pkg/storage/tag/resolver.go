package tag

import (
	"context"
	"time"

	"bonanza.build/pkg/storage/object"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Resolver of tags. TSignedValue is SignedValue for resolvers that
// guarantee that the signatures of the values they return have been
// validated, and UnvalidatedSignedValue otherwise.
type Resolver[TNamespace, TSignedValue any] interface {
	ResolveTag(ctx context.Context, namespace TNamespace, key Key, minimumTimestamp *time.Time) (value TSignedValue, complete bool, err error)
}

// ResolveCompleteTag resolves a tag, and only returns the tag's value
// if the graph it references is complete.
func ResolveCompleteTag[TNamespace, TSignedValue any](
	ctx context.Context,
	resolver Resolver[TNamespace, TSignedValue],
	namespace TNamespace,
	key Key,
	minimumTimestamp *time.Time,
) (TSignedValue, error) {
	signedValue, complete, err := resolver.ResolveTag(ctx, namespace, key, minimumTimestamp)
	if err != nil {
		var badSignedValue TSignedValue
		return badSignedValue, err
	}
	if !complete {
		var badSignedValue TSignedValue
		return badSignedValue, status.Error(codes.NotFound, "Tag refers to incomplete graph")
	}
	return signedValue, nil
}

// ResolverForTesting is an instantiated version of Resolver, which may
// be used to generate mocks for tests.
type ResolverForTesting Resolver[object.Namespace, UnvalidatedSignedValue]
