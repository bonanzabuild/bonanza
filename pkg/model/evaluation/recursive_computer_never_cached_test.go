package evaluation_test

import (
	"context"
	"testing"

	model_core "bonanza.build/pkg/model/core"
	model_evaluation "bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"
)

const cacheTestNeverCachedKeyType = "google.protobuf.BytesValue"

func newCacheTestNeverCachedKeyTypes(t *testing.T) *model_evaluation.NeverCachedKeyTypes {
	neverCached, err := model_evaluation.NewNeverCachedKeyTypes(
		[]string{cacheTestNeverCachedKeyType},
		/* frontier = */ nil,
	)
	require.NoError(t, err)
	return neverCached
}

// neverCachedTestGraph returns a graph in which keys that are never
// cached (N*) and keys that are cached (C*) alternate:
//
//	R -> C2 -> N3 -> C1 -> N1 -> A
//	R -> N2 -> {N1, B}
//	C2 -> {N1, C1}
//
// A and B are overridden.
func neverCachedTestGraph() (map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool), uint32, uint32, []uint32, []uint32) {
	const keyA, keyB = 1, 2
	const keyC1, keyC2, keyR = 10, 11, 12
	const keyN1, keyN2, keyN3 = cacheTestNeverCachedKeyBase + 1, cacheTestNeverCachedKeyBase + 2, cacheTestNeverCachedKeyBase + 3
	sum := func(keys ...uint32) func(get func(uint32) (uint32, bool)) (uint32, bool) {
		return func(get func(uint32) (uint32, bool)) (uint32, bool) {
			total, allOK := uint32(len(keys)), true
			for _, key := range keys {
				v, ok := get(key)
				total = total*31 + v
				allOK = allOK && ok
			}
			return total, allOK
		}
	}
	return map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
			keyN1: sum(keyA),
			keyC1: sum(keyN1),
			keyN3: sum(keyC1),
			keyN2: sum(keyN1, keyB),
			keyC2: sum(keyN3, keyN1, keyC1),
			keyR:  sum(keyC2, keyN2),
		}, keyR, keyA,
		[]uint32{keyN1, keyN2, keyN3},
		[]uint32{keyC1, keyC2, keyR}
}

// TestNewNeverCachedKeyTypes checks which sets of key types are
// accepted.
func TestNewNeverCachedKeyTypes(t *testing.T) {
	t.Run("Empty", func(t *testing.T) {
		// Without any key types, tag keys remain identical to the
		// ones of builders that cache every key.
		neverCached, err := model_evaluation.NewNeverCachedKeyTypes(nil, nil)
		require.NoError(t, err)
		require.Nil(t, neverCached)
		require.Nil(t, neverCached.GetHash())
	})

	t.Run("Frontier", func(t *testing.T) {
		// Keys of the frontier have deep entries, so they cannot
		// be never cached.
		_, err := model_evaluation.NewNeverCachedKeyTypes([]string{"google.protobuf.Int64Value"}, cacheTestFrontier)
		require.EqualError(t, err, "key type google.protobuf.Int64Value cannot be never cached, as it is part of the frontier")
	})

	t.Run("Hash", func(t *testing.T) {
		neverCached1, err := model_evaluation.NewNeverCachedKeyTypes([]string{"a.B", "a.A"}, nil)
		require.NoError(t, err)
		neverCached2, err := model_evaluation.NewNeverCachedKeyTypes([]string{"a.A", "a.B"}, nil)
		require.NoError(t, err)
		neverCached3, err := model_evaluation.NewNeverCachedKeyTypes([]string{"a.A"}, nil)
		require.NoError(t, err)
		require.Len(t, neverCached1.GetHash(), 32)
		require.Equal(t, neverCached1.GetHash(), neverCached2.GetHash())
		require.NotEqual(t, neverCached1.GetHash(), neverCached3.GetHash())
	})
}

// TestRecursiveComputerNeverCachedDeterminism builds a graph with all
// keys cached, and records the keys and values of all keys. It then
// builds the same graph with keys that are never cached, both from
// scratch and against a warm cache, and requires that every value that
// is recomputed is identical, and that no tags are written for keys
// that are never cached.
func TestRecursiveComputerNeverCachedDeterminism(t *testing.T) {
	ctx := context.Background()
	functions, keyR, keyA, neverCachedKeys, _ := neverCachedTestGraph()
	overrides := map[uint32]uint32{keyA: 3, 2: 5}

	buildAndRecord := func(h *cacheTestHarness, inspect func(rc *model_evaluation.RecursiveComputer[object.LocalReference, model_core.ReferenceMetadata])) (uint32, map[uint32]int, map[object.LocalReference]object.LocalReference) {
		var references map[object.LocalReference]object.LocalReference
		h.inspect = func(rc *model_evaluation.RecursiveComputer[object.LocalReference, model_core.ReferenceMetadata]) {
			references = model_evaluation.DependenciesHashRecordReferencesForTesting(rc)
			if inspect != nil {
				inspect(rc)
			}
		}
		value, evaluations := h.build(ctx, t, functions, overrides, keyR)
		return value, evaluations, references
	}

	// Use the same probe key in every build, so that its value is
	// compared as well.
	hBaseline := newCacheTestHarness(t)
	hBaseline.probeName = "probe"
	expectedValue, _, expectedReferences := buildAndRecord(hBaseline, nil)
	require.Len(t, expectedReferences, len(functions)+1)

	h := newCacheTestHarness(t)
	h.probeName = "probe"
	h.neverCached = newCacheTestNeverCachedKeyTypes(t)

	value, evaluations, references := buildAndRecord(h, nil)
	require.Equal(t, expectedValue, value)
	require.Equal(t, expectedReferences, references)
	for _, key := range neverCachedKeys {
		require.NotZero(t, evaluations[key], "key %d", key)
	}

	_, _, references = buildAndRecord(h, func(rc *model_evaluation.RecursiveComputer[object.LocalReference, model_core.ReferenceMetadata]) {
		// No tags are written for keys that are never cached.
		for _, key := range neverCachedKeys {
			tagKeyHash, err := model_evaluation.InitialLookupTagKeyHashForTesting(rc, cacheTestKeyReference(key))
			require.NoError(t, err)
			h.storage.lock.Lock()
			_, found := h.storage.tags[tagKeyHash]
			h.storage.lock.Unlock()
			require.False(t, found, "key %d", key)
		}
	})
	for keyReference, reference := range references {
		require.Equal(t, expectedReferences[keyReference], reference)
	}
}

// TestRecursiveComputerNeverCachedMixedChain lets two fresh builders
// share one storage. The second builder must obtain every key that is
// cached from the cache. Only keys that are never cached may be
// recomputed.
func TestRecursiveComputerNeverCachedMixedChain(t *testing.T) {
	ctx := context.Background()
	functions, keyR, keyA, _, _ := neverCachedTestGraph()
	overrides := map[uint32]uint32{keyA: 3, 2: 5}

	h1 := newCacheTestHarness(t)
	h1.neverCached = newCacheTestNeverCachedKeyTypes(t)
	value1, evaluations1 := h1.build(ctx, t, functions, overrides, keyR)
	require.Len(t, evaluations1, len(functions))

	h2 := newCacheTestHarnessWithStorage(h1.storage)
	h2.probeName = "second"
	h2.neverCached = newCacheTestNeverCachedKeyTypes(t)
	value2, evaluations2 := h2.build(ctx, t, functions, overrides, keyR)
	require.Equal(t, value1, value2)
	for key := range evaluations2 {
		require.GreaterOrEqual(t, key, uint32(cacheTestNeverCachedKeyBase), "key %d of a type that is cached was recomputed", key)
	}
}

// TestRecursiveComputerNeverCachedInvalidation checks that changing an
// input of a key that is never cached invalidates the cache entries of
// the keys that are cached above it.
func TestRecursiveComputerNeverCachedInvalidation(t *testing.T) {
	ctx := context.Background()
	functions, keyR, keyA, _, cachedKeys := neverCachedTestGraph()

	// Expected values, computed without a cache.
	expected := func(a uint32) uint32 {
		value, _ := newCacheTestHarness(t).build(ctx, t, functions, map[uint32]uint32{keyA: a, 2: 5}, keyR)
		return value
	}
	value3, value4 := expected(3), expected(4)
	require.NotEqual(t, value3, value4)

	h := newCacheTestHarness(t)
	h.neverCached = newCacheTestNeverCachedKeyTypes(t)
	value, _ := h.build(ctx, t, functions, map[uint32]uint32{keyA: 3, 2: 5}, keyR)
	require.Equal(t, value3, value)

	// A only reaches the keys that are cached through N1. All of
	// them are evaluated again.
	value, evaluations := h.build(ctx, t, functions, map[uint32]uint32{keyA: 4, 2: 5}, keyR)
	require.Equal(t, value4, value)
	for _, key := range cachedKeys {
		require.NotZero(t, evaluations[key], "key %d", key)
	}

	// Going back obtains everything that is cached from the cache.
	value, evaluations = h.build(ctx, t, functions, map[uint32]uint32{keyA: 3, 2: 5}, keyR)
	require.Equal(t, value3, value)
	for _, key := range cachedKeys {
		require.Zero(t, evaluations[key], "key %d", key)
	}
}

// TestRecursiveComputerNeverCachedWithDeepEntries checks that keys
// that are never cached and lie between a key having deep entries and
// its cut are skipped by hits on that key's deep entries, and that
// walks of cuts pass through them.
func TestRecursiveComputerNeverCachedWithDeepEntries(t *testing.T) {
	ctx := context.Background()
	const keyA, keyB = 1, 2
	const keyL1, keyL2 = cacheTestFrontierKeyBase + 1, cacheTestFrontierKeyBase + 2
	const keyH = cacheTestDeepFrontierKeyBase + 1
	const keyR = cacheTestTopKeyBase + 1
	const keyN = cacheTestNeverCachedKeyBase + 1
	functions := map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
		// R -> H -> N -> {L1, L2}, L1 -> A, L2 -> B % 2.
		keyR: func(get func(uint32) (uint32, bool)) (uint32, bool) { return get(keyH) },
		keyH: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			n, ok := get(keyN)
			return 10 * n, ok
		},
		keyN: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			l1, okL1 := get(keyL1)
			l2, okL2 := get(keyL2)
			return l1 + l2, okL1 && okL2
		},
		keyL1: func(get func(uint32) (uint32, bool)) (uint32, bool) { return get(keyA) },
		keyL2: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			b, ok := get(keyB)
			return b % 2, ok
		},
	}
	h := newCacheTestHarness(t)
	h.frontier = cacheTestDeepFrontier
	h.neverCached = newCacheTestNeverCachedKeyTypes(t)

	value, evaluations := h.build(ctx, t, functions, map[uint32]uint32{keyA: 5, keyB: 1}, keyR)
	require.Equal(t, uint32(60), value)
	require.Len(t, evaluations, len(functions))

	// Changing B such that L2 remains the same yields a hit on the
	// deep entry of R that stops at the "low" tier, meaning that
	// neither H nor N are evaluated.
	value, evaluations = h.build(ctx, t, functions, map[uint32]uint32{keyA: 5, keyB: 3}, keyR)
	require.Equal(t, uint32(60), value)
	require.Equal(t, map[uint32]int{keyL2: 1}, evaluations)

	// Changing A recomputes N, H and R.
	value, evaluations = h.build(ctx, t, functions, map[uint32]uint32{keyA: 6, keyB: 3}, keyR)
	require.Equal(t, uint32(70), value)
	require.Equal(t, map[uint32]int{keyL1: 1, keyN: 1, keyH: 1, keyR: 1}, evaluations)
}
