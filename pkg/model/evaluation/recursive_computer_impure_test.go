package evaluation_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	model_evaluation "bonanza.build/pkg/model/evaluation"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

// newImpureTestHarness creates a harness for testing builds that
// evaluate keys of a function that is not pure. Keys starting at
// cacheTestSourceKeyBase are not pure, and are part of the bottom tier
// of the frontier. Keys starting at cacheTestNeverCachedKeyBase are
// never cached.
func newImpureTestHarness(storage *cacheTestStorage, now time.Time) *cacheTestHarness {
	h := newCacheTestHarnessWithStorage(storage)
	h.clock.now = now
	h.frontier = util.Must(model_evaluation.NewFrontier([]model_evaluation.FrontierTier{{
		Name:     "source",
		KeyTypes: []string{"google.protobuf.DoubleValue"},
	}}))
	h.neverCached = util.Must(model_evaluation.NewNeverCachedKeyTypes([]string{"google.protobuf.BytesValue"}, h.frontier))
	h.impureKeyTypes = []string{"google.protobuf.DoubleValue"}
	h.concurrentUploaders = 2
	// Harnesses share storage. Give each of them its own probe key,
	// so that it is evaluated in every build.
	h.probeName = fmt.Sprintf("probe-%d", impureTestHarnessCount.Add(1))
	return h
}

var impureTestHarnessCount atomic.Uint32

// Keys used by tests of keys of functions that are not pure.
const (
	// Key for which an override is provided.
	impureTestKeyX = 1
	// Key of a function that is not pure: it may return a
	// different value in every build that evaluates it.
	impureTestKeyK = cacheTestSourceKeyBase + 1
	// Pure key depending on K, which is cached.
	impureTestKeyJ = 10
	// Pure key depending on K, which is never cached. Builds that
	// look up the root key evaluate it, and thus obtain the value
	// of K.
	impureTestKeyL = cacheTestNeverCachedKeyBase + 1
	// Root key, depending on J and L. Its value encodes the values
	// of K that it observed through both of them.
	impureTestKeyRoot = 100
)

var impureTestOverrides = map[uint32]uint32{impureTestKeyX: 7}

// newImpureTestFunctions returns the functions of the keys used by
// tests of keys of functions that are not pure, where K evaluates to
// a given value.
func newImpureTestFunctions(valueOfK uint32) map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool) {
	return map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
		impureTestKeyK: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			_, ok := get(impureTestKeyX)
			return valueOfK, ok
		},
		impureTestKeyJ: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			k, ok := get(impureTestKeyK)
			return 10 * k, ok
		},
		impureTestKeyL: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			return get(impureTestKeyK)
		},
		impureTestKeyRoot: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			j, okJ := get(impureTestKeyJ)
			l, okL := get(impureTestKeyL)
			return 1000*j + l, okJ && okL
		},
	}
}

// impureTestRootValue returns the value of the root key if both J and
// L observed the same value of K.
func impureTestRootValue(k uint32) uint32 {
	return 1000*10*k + k
}

func TestRecursiveComputerImpureKeys(t *testing.T) {
	ctx := context.Background()
	storage := newCacheTestStorage()
	t0 := time.Unix(1700000000, 0)

	// Build 0 evaluates K to 1. Its writes of the values of K
	// arrive at storage late, e.g. due to latency of replication
	// between data centers. All other cache entries it writes
	// arrive immediately.
	h0 := newImpureTestHarness(storage, t0)
	h0.holdResultTags = true
	value, evaluations := h0.build(ctx, t, newImpureTestFunctions(1), impureTestOverrides, impureTestKeyRoot)
	require.Equal(t, impureTestRootValue(1), value)
	require.Equal(t, 1, evaluations[impureTestKeyK])

	// Build 1 starts later. As the value of K written by build 0
	// has not arrived yet, it evaluates K again, yielding 2. Even
	// though cache entries derived from K = 1 are present, every
	// key in the build observes K = 2: J is not obtained from the
	// cache, as its cache entries are keyed by the value of K.
	h1 := newImpureTestHarness(storage, t0.Add(time.Minute))
	value, evaluations = h1.build(ctx, t, newImpureTestFunctions(2), impureTestOverrides, impureTestKeyRoot)
	require.Equal(t, impureTestRootValue(2), value)
	require.Equal(t, 1, evaluations[impureTestKeyK])
	require.Equal(t, 1, evaluations[impureTestKeyJ])

	// The value of K written by build 0 arrives. As it is older,
	// storage keeps it instead of the one written by build 1.
	h0.releaseResultTags()

	// Build 2 obtains K = 1 from the cache, and only obtains cache
	// entries derived from it. Nothing besides L, which is never
	// cached, needs to be evaluated.
	h2 := newImpureTestHarness(storage, t0.Add(2*time.Minute))
	value, evaluations = h2.build(ctx, t, newImpureTestFunctions(3), impureTestOverrides, impureTestKeyRoot)
	require.Equal(t, impureTestRootValue(1), value)
	require.Zero(t, evaluations[impureTestKeyK])
	require.Zero(t, evaluations[impureTestKeyJ])
	require.Zero(t, evaluations[impureTestKeyRoot])
	require.NotZero(t, evaluations[impureTestKeyL])
}

// impureTestKeyTop is a root key like impureTestKeyRoot, except that it
// belongs to the top tier of the frontier used by
// newImpureWholeBuildTestHarness(), which has a deep entry for the
// empty stop set (i.e., an entry for the build as a whole).
const impureTestKeyTop = cacheTestTopKeyBase + 100

// newImpureWholeBuildTestHarness is identical to newImpureTestHarness(),
// except that keys starting at cacheTestTopKeyBase are part of a top
// tier, having deep entries for the empty stop set and for the stop set
// containing the tier of K.
func newImpureWholeBuildTestHarness(storage *cacheTestStorage, now time.Time) *cacheTestHarness {
	h := newImpureTestHarness(storage, now)
	h.frontier = util.Must(model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
		{
			Name:     "source",
			KeyTypes: []string{"google.protobuf.DoubleValue"},
		},
		{
			Name:         "top",
			KeyTypes:     []string{"google.protobuf.Int32Value"},
			DeepStopSets: [][]string{{}, {"source"}},
		},
	}))
	h.neverCached = util.Must(model_evaluation.NewNeverCachedKeyTypes([]string{"google.protobuf.BytesValue"}, h.frontier))
	return h
}

// newImpureWholeBuildTestFunctions is identical to
// newImpureTestFunctions(), except that the root key is
// impureTestKeyTop.
func newImpureWholeBuildTestFunctions(valueOfK uint32) map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool) {
	functions := newImpureTestFunctions(valueOfK)
	functions[impureTestKeyTop] = functions[impureTestKeyRoot]
	delete(functions, impureTestKeyRoot)
	return functions
}

func TestRecursiveComputerImpureKeysWholeBuildEntry(t *testing.T) {
	// The deep entry for the empty stop set is keyed by the
	// overrides alone, and storage keeps the one written last. A
	// build may have written it using a value of K that storage did
	// not keep. Builds hitting it must check that storage still
	// keeps the values of K that it was derived from.
	ctx := context.Background()
	storage := newCacheTestStorage()
	t0 := time.Unix(1700000000, 0)

	// Build A evaluates K to 1. Its writes of the values of K
	// arrive at storage late.
	hA := newImpureWholeBuildTestHarness(storage, t0)
	hA.holdResultTags = true
	value, _ := hA.build(ctx, t, newImpureWholeBuildTestFunctions(1), impureTestOverrides, impureTestKeyTop)
	require.Equal(t, impureTestRootValue(1), value)

	// Build B finds the entry for the empty stop set written by
	// build A, but storage does not have the values of K it lists.
	// It evaluates K to 2, and overwrites the entry.
	supersededBefore := model_evaluation.DeepEntryLookupsForTesting("Superseded")
	hB := newImpureWholeBuildTestHarness(storage, t0.Add(time.Minute))
	value, evaluations := hB.build(ctx, t, newImpureWholeBuildTestFunctions(2), impureTestOverrides, impureTestKeyTop)
	require.Equal(t, impureTestRootValue(2), value)
	require.Equal(t, 1, evaluations[impureTestKeyK])
	require.Equal(t, supersededBefore+1, model_evaluation.DeepEntryLookupsForTesting("Superseded"))

	// The values of K written by build A arrive. As they are older,
	// storage keeps them.
	hA.releaseResultTags()

	// Build C finds the entry written by build B, which was derived
	// from K = 2. It must not use it, and obtains the entries
	// derived from K = 1 instead, without evaluating anything.
	hC := newImpureWholeBuildTestHarness(storage, t0.Add(2*time.Minute))
	value, evaluations = hC.build(ctx, t, newImpureWholeBuildTestFunctions(3), impureTestOverrides, impureTestKeyTop)
	require.Equal(t, impureTestRootValue(1), value)
	require.Zero(t, evaluations[impureTestKeyK])
	require.Zero(t, evaluations[impureTestKeyJ])
	require.Zero(t, evaluations[impureTestKeyTop])
	require.Equal(t, supersededBefore+2, model_evaluation.DeepEntryLookupsForTesting("Superseded"))

	// Build C wrote an entry for the empty stop set derived from
	// K = 1, which build D can use. It evaluates nothing below the
	// root key.
	hitsBefore := model_evaluation.DeepEntryLookupsForTesting("Hit")
	hD := newImpureWholeBuildTestHarness(storage, t0.Add(3*time.Minute))
	value, evaluations = hD.build(ctx, t, newImpureWholeBuildTestFunctions(4), impureTestOverrides, impureTestKeyTop)
	require.Equal(t, impureTestRootValue(1), value)
	require.Zero(t, evaluations[impureTestKeyK])
	require.Zero(t, evaluations[impureTestKeyL])
	require.Equal(t, hitsBefore+1, model_evaluation.DeepEntryLookupsForTesting("Hit"))
	require.Equal(t, supersededBefore+2, model_evaluation.DeepEntryLookupsForTesting("Superseded"))
}

func TestRecursiveComputerImpureKeysWholeBuildEntryNotWritten(t *testing.T) {
	// A build that wrote a value of K that storage did not keep
	// must not write an entry for the empty stop set. It would list
	// the value of K that storage did not keep, and replace an
	// entry written by a build whose value of K was kept.
	ctx := context.Background()
	storage := newCacheTestStorage()
	t0 := time.Unix(1700000000, 0)

	// Build A evaluates K to 1, and writes an entry for the empty
	// stop set. Its values of K arrive at storage late.
	hA := newImpureWholeBuildTestHarness(storage, t0)
	hA.holdResultTags = true
	value, _ := hA.build(ctx, t, newImpureWholeBuildTestFunctions(1), impureTestOverrides, impureTestKeyTop)
	require.Equal(t, impureTestRootValue(1), value)

	// Build B evaluates K to 2. Right before its value of K is
	// written, the values of build A arrive. Storage keeps those,
	// so build B does not write an entry for the empty stop set.
	supersededWritesBefore := model_evaluation.DeepEntryWritesForTesting("Superseded")
	hB := newImpureWholeBuildTestHarness(storage, t0.Add(time.Minute))
	var releaseOnce sync.Once
	hB.beforeResultTag = func() { releaseOnce.Do(hA.releaseResultTags) }
	value, _ = hB.build(ctx, t, newImpureWholeBuildTestFunctions(2), impureTestOverrides, impureTestKeyTop)
	require.Equal(t, impureTestRootValue(2), value)
	require.Equal(t, supersededWritesBefore+1, model_evaluation.DeepEntryWritesForTesting("Superseded"))

	// Build C hits the entry written by build A.
	hitsBefore := model_evaluation.DeepEntryLookupsForTesting("Hit")
	supersededBefore := model_evaluation.DeepEntryLookupsForTesting("Superseded")
	hC := newImpureWholeBuildTestHarness(storage, t0.Add(2*time.Minute))
	value, evaluations := hC.build(ctx, t, newImpureWholeBuildTestFunctions(3), impureTestOverrides, impureTestKeyTop)
	require.Equal(t, impureTestRootValue(1), value)
	require.Zero(t, evaluations[impureTestKeyK])
	require.Zero(t, evaluations[impureTestKeyL])
	require.Equal(t, hitsBefore+1, model_evaluation.DeepEntryLookupsForTesting("Hit"))
	require.Equal(t, supersededBefore, model_evaluation.DeepEntryLookupsForTesting("Superseded"))
}
