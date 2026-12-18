package evaluation

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	neverCachedPrometheusMetrics sync.Once

	neverCachedKeysTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: "bonanza",
			Subsystem: "evaluation",
			Name:      "never_cached_keys_total",
			Help:      "Number of evaluated keys whose types are never cached, for which no cache entries were written.",
		},
	)
)

func registerNeverCachedMetrics() {
	neverCachedPrometheusMetrics.Do(func() {
		prometheus.MustRegister(neverCachedKeysTotal)
	})
}

// NeverCachedKeyTypes is a set of key types whose values are never
// stored in the evaluation cache. Keys of these types are computed on
// demand: no tags are resolved or written for them, and no lookup
// results are created for them. This is useful for key types whose
// values are cheaper to compute than to look up.
//
// Keys of these types are hoisted by their parents, like keys of the
// frontier. Lookups of parents therefore use their values, meaning
// that they are recomputed when a parent is looked up.
//
// Only key types of pure functions may be part of the set: functions
// whose values only depend on their keys and the values of their
// dependencies. Functions that execute commands, fetch files, or read
// anything else may yield different values when they are recomputed.
// This is checked when the set is declared (see generate_computer).
// Keys whose types are part of the frontier have deep entries, so they
// cannot be part of the set either.
//
// As the set affects the shape of graphlets and which keys have cache
// entries at all, it is identified by a hash that is part of
// ActionTagKeyData. Builders using different sets don't share cache
// entries.
type NeverCachedKeyTypes struct {
	keyTypes map[string]struct{}
	hash     []byte
}

// NewNeverCachedKeyTypes creates a set of key types that are never
// cached. An error is returned if any of the key types is part of the
// frontier. Nil is returned if no key types are provided, so that tag
// keys remain identical to the ones of builders that cache every key.
func NewNeverCachedKeyTypes(keyTypes []string, frontier *Frontier) (*NeverCachedKeyTypes, error) {
	n := &NeverCachedKeyTypes{
		keyTypes: make(map[string]struct{}, len(keyTypes)),
	}
	for _, keyType := range keyTypes {
		if frontier.getTier(keyType) >= 0 {
			return nil, fmt.Errorf("key type %s cannot be never cached, as it is part of the frontier", keyType)
		}
		n.keyTypes[keyType] = struct{}{}
	}
	if len(n.keyTypes) == 0 {
		return nil, nil
	}

	hasher := sha256.New()
	for _, keyType := range slices.Sorted(maps.Keys(n.keyTypes)) {
		hasher.Write([]byte(keyType))
		hasher.Write([]byte{0})
	}
	n.hash = hasher.Sum(nil)
	return n, nil
}

// GetHash returns a hash of the key types, which needs to be stored in
// ActionTagKeyData. Nil is returned if no key
// types are never cached.
func (n *NeverCachedKeyTypes) GetHash() []byte {
	if n == nil {
		return nil
	}
	return n.hash
}

// contains returns whether keys of a given type are never cached.
func (n *NeverCachedKeyTypes) contains(keyTypeName string) bool {
	if n == nil {
		return false
	}
	_, ok := n.keyTypes[keyTypeName]
	return ok
}
