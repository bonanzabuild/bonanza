package namespacemapping

import (
	"context"
	"time"

	"bonanza.build/pkg/storage/tag"
)

type namespaceAddingResolver[TNamespace, TSignedValue any] struct {
	base      tag.Resolver[TNamespace, TSignedValue]
	namespace TNamespace
}

// NewNamespaceAddingResolver creates a decorator for Resolver that
// converts the ReferenceFormat provided to ResolveTag() to full object
// namespaces. This is useful if the client is oblivious of namespaces,
// but the storage backend requires them (e.g., a networked multi-tenant
// storage server).
func NewNamespaceAddingResolver[TNamespace, TSignedValue any](base tag.Resolver[TNamespace, TSignedValue], namespace TNamespace) tag.Resolver[struct{}, TSignedValue] {
	return &namespaceAddingResolver[TNamespace, TSignedValue]{
		base:      base,
		namespace: namespace,
	}
}

func (d *namespaceAddingResolver[TNamespace, TSignedValue]) ResolveTag(ctx context.Context, namespace struct{}, key tag.Key, minimumTimestamp *time.Time) (TSignedValue, bool, error) {
	return d.base.ResolveTag(ctx, d.namespace, key, minimumTimestamp)
}
