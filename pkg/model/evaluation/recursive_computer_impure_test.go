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
	// Storage only processes the value of K once build B completed,
	// so that it is not restarted.
	supersededWritesBefore := model_evaluation.DeepEntryWritesForTesting("Superseded")
	hB := newImpureWholeBuildTestHarness(storage, t0.Add(time.Minute))
	var releaseOnce sync.Once
	hB.beforeResultTag = func() { releaseOnce.Do(hA.releaseResultTags) }
	hB.resultTagGate = make(chan struct{})
	var openOnce sync.Once
	hB.afterProbe = func() { openOnce.Do(func() { close(hB.resultTagGate) }) }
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

// impureRestartTest coordinates builds whose evaluation needs to be in
// progress when storage reports the values of K that they wrote. L,
// which is never cached and thus evaluated by every attempt to perform
// the build, waits until the values of K written by the attempt have
// been processed by storage and compared with the values that storage
// kept, if the attempt evaluated K.
type impureRestartTest struct {
	t *testing.T
	h *cacheTestHarness

	lock       sync.Mutex
	kEvaluated bool
	kWritten   chan struct{}
	closeOnce  *sync.Once
}

// newImpureRestartTest creates a harness using newImpureTestHarness()
// that evaluates and uploads keys the way the executor does, and
// installs hooks for coordinating with the evaluation of L.
func newImpureRestartTest(t *testing.T, storage *cacheTestStorage, now time.Time, beforeAttempt, beforeResultTag func(attempt int)) *impureRestartTest {
	rt := &impureRestartTest{
		t: t,
		h: newImpureTestHarness(storage, now),
	}
	rt.h.executorUploaders = 2
	attempts := 0
	rt.h.beforeAttempt = func(attempt int) {
		attempts = attempt
		rt.lock.Lock()
		rt.kEvaluated = false
		rt.kWritten = make(chan struct{})
		rt.closeOnce = &sync.Once{}
		rt.lock.Unlock()
		if beforeAttempt != nil {
			beforeAttempt(attempt)
		}
	}
	if beforeResultTag != nil {
		rt.h.beforeResultTag = func() { beforeResultTag(attempts) }
	}
	rt.h.afterResultTag = func() {
		rt.lock.Lock()
		kWritten, closeOnce := rt.kWritten, rt.closeOnce
		rt.lock.Unlock()
		closeOnce.Do(func() { close(kWritten) })
	}
	return rt
}

// functions returns the functions of the keys, where K evaluates to a
// given value.
func (rt *impureRestartTest) functions(valueOfK uint32) map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool) {
	functions := newImpureTestFunctions(valueOfK)
	computeK := functions[impureTestKeyK]
	functions[impureTestKeyK] = func(get func(uint32) (uint32, bool)) (uint32, bool) {
		v, ok := computeK(get)
		if ok {
			rt.lock.Lock()
			rt.kEvaluated = true
			rt.lock.Unlock()
		}
		return v, ok
	}
	computeL := functions[impureTestKeyL]
	functions[impureTestKeyL] = func(get func(uint32) (uint32, bool)) (uint32, bool) {
		v, ok := computeL(get)
		if ok {
			rt.lock.Lock()
			kEvaluated, kWritten := rt.kEvaluated, rt.kWritten
			rt.lock.Unlock()
			if kEvaluated {
				select {
				case <-kWritten:
				case <-time.After(10 * time.Second):
					rt.t.Error("Value of K was not written")
				}
				model_evaluation.WaitForOutcomeComparisonsForTesting(rt.h.currentComputer.Load())
			}
		}
		return v, ok
	}
	return functions
}

func TestRecursiveComputerSupersededRestarts(t *testing.T) {
	ctx := context.Background()
	t0 := time.Unix(1700000000, 0)

	t.Run("RestartOnDifferentOutcome", func(t *testing.T) {
		// Build A evaluates K to 1, but its value of K arrives
		// late. Build B evaluates K to 2 in the meantime. When
		// it writes its value of K, storage reports that it
		// kept the older value written by build A, which
		// describes another outcome. Build B stops starting new
		// work, lets L complete, and is restarted. It completes
		// using K = 1. Only the keys depending on K needed to be
		// evaluated during the first attempt.
		storage := newCacheTestStorage()
		hA := newImpureTestHarness(storage, t0)
		hA.holdResultTags = true
		value, _ := hA.build(ctx, t, newImpureTestFunctions(1), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(1), value)

		differentBefore := model_evaluation.ImpureResultsForTesting("different_outcome")
		rtB := newImpureRestartTest(t, storage, t0.Add(time.Minute), nil, func(attempt int) {
			if attempt == 1 {
				hA.releaseResultTags()
			}
		})
		value, evaluations := rtB.h.build(ctx, t, rtB.functions(2), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(1), value)
		require.Equal(t, uint32(1), rtB.h.restarts)
		require.Equal(t, 1, evaluations[impureTestKeyK])
		require.Zero(t, rtB.h.cancelledEvaluations)
		require.Greater(t, model_evaluation.ImpureResultsForTesting("different_outcome"), differentBefore)
	})

	t.Run("NoRestartForSameOutcome", func(t *testing.T) {
		// If build B obtains a value of K that describes the
		// same outcome as the one of build A, it is not
		// restarted, even though storage keeps the value of
		// build A. Build B continues to use its own value.
		// Subsequent builds use the one of build A.
		storage := newCacheTestStorage()
		hA := newImpureTestHarness(storage, t0)
		hA.holdResultTags = true
		hA.build(ctx, t, newImpureTestFunctions(1), impureTestOverrides, impureTestKeyRoot)

		sameBefore := model_evaluation.ImpureResultsForTesting("same_outcome")
		differentBefore := model_evaluation.ImpureResultsForTesting("different_outcome")
		rtB := newImpureRestartTest(t, storage, t0.Add(time.Minute), nil, func(attempt int) {
			hA.releaseResultTags()
		})
		value, evaluations := rtB.h.build(ctx, t, rtB.functions(cacheTestProvenanceUnit+1), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(cacheTestProvenanceUnit+1), value)
		require.Zero(t, rtB.h.restarts)
		require.Equal(t, 1, evaluations[impureTestKeyK])
		require.Greater(t, model_evaluation.ImpureResultsForTesting("same_outcome"), sameBefore)
		require.Equal(t, differentBefore, model_evaluation.ImpureResultsForTesting("different_outcome"))

		hC := newImpureTestHarness(storage, t0.Add(2*time.Minute))
		value, evaluations = hC.build(ctx, t, newImpureTestFunctions(3), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(1), value)
		require.Zero(t, evaluations[impureTestKeyK])
	})

	t.Run("NoRestartForSameValue", func(t *testing.T) {
		// If build B obtains the same value as build A, storage
		// keeps a value having the same reference.
		storage := newCacheTestStorage()
		hA := newImpureTestHarness(storage, t0)
		hA.holdResultTags = true
		hA.build(ctx, t, newImpureTestFunctions(1), impureTestOverrides, impureTestKeyRoot)

		sameBefore := model_evaluation.ImpureResultsForTesting("same_reference")
		rtB := newImpureRestartTest(t, storage, t0.Add(time.Minute), nil, func(attempt int) {
			hA.releaseResultTags()
		})
		value, evaluations := rtB.h.build(ctx, t, rtB.functions(1), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(1), value)
		require.Zero(t, rtB.h.restarts)
		require.Equal(t, 1, evaluations[impureTestKeyK])
		require.Greater(t, model_evaluation.ImpureResultsForTesting("same_reference"), sameBefore)
	})

	t.Run("RepeatedLosses", func(t *testing.T) {
		// Build B is superseded by build A. After the value of
		// build A is evicted, its restarted evaluation evaluates
		// K once more, and is superseded by build C, whose value
		// is even older. After restarting once more, it completes
		// using K = 3. No value is older, so restarting ends.
		storage := newCacheTestStorage()
		hA := newImpureTestHarness(storage, t0)
		hA.holdResultTags = true
		hA.build(ctx, t, newImpureTestFunctions(1), impureTestOverrides, impureTestKeyRoot)
		hC := newImpureTestHarness(storage, t0.Add(-time.Minute))
		hC.holdResultTags = true
		hC.build(ctx, t, newImpureTestFunctions(3), impureTestOverrides, impureTestKeyRoot)

		rtB := newImpureRestartTest(t, storage, t0.Add(time.Minute), func(attempt int) {
			if attempt == 2 {
				storage.evictResultTags()
			}
		}, func(attempt int) {
			switch attempt {
			case 1:
				hA.releaseResultTags()
			case 2:
				hC.releaseResultTags()
			}
		})
		value, evaluations := rtB.h.build(ctx, t, rtB.functions(2), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(3), value)
		require.Equal(t, uint32(2), rtB.h.restarts)
		require.Equal(t, 2, evaluations[impureTestKeyK])
		require.Zero(t, rtB.h.cancelledEvaluations)
	})

	t.Run("NoRestartAfterCompletion", func(t *testing.T) {
		// A value that storage reports as superseded after all
		// requested keys were evaluated does not cause a restart,
		// as no work remains to be saved. The build used K = 2
		// throughout. It does not write an entry for the empty
		// stop set, so that the next build hits the one written
		// by the build whose value of K was kept, without
		// evaluating anything.
		storage := newCacheTestStorage()
		hA := newImpureWholeBuildTestHarness(storage, t0)
		hA.holdResultTags = true
		hA.build(ctx, t, newImpureWholeBuildTestFunctions(1), impureTestOverrides, impureTestKeyTop)

		differentBefore := model_evaluation.ImpureResultsForTesting("different_outcome")
		supersededWritesBefore := model_evaluation.DeepEntryWritesForTesting("Superseded")
		hB := newImpureWholeBuildTestHarness(storage, t0.Add(time.Minute))
		hB.executorUploaders = 2
		hB.resultTagGate = make(chan struct{})
		var openOnce sync.Once
		hB.afterProbe = func() {
			openOnce.Do(func() {
				hA.releaseResultTags()
				close(hB.resultTagGate)
			})
		}
		value, _ := hB.build(ctx, t, newImpureWholeBuildTestFunctions(2), impureTestOverrides, impureTestKeyTop)
		require.Equal(t, impureTestRootValue(2), value)
		require.Zero(t, hB.restarts)
		require.Greater(t, model_evaluation.ImpureResultsForTesting("different_outcome"), differentBefore)
		require.Equal(t, supersededWritesBefore+1, model_evaluation.DeepEntryWritesForTesting("Superseded"))

		hitsBefore := model_evaluation.DeepEntryLookupsForTesting("Hit")
		hC := newImpureWholeBuildTestHarness(storage, t0.Add(2*time.Minute))
		hC.executorUploaders = 2
		value, evaluations := hC.build(ctx, t, newImpureWholeBuildTestFunctions(3), impureTestOverrides, impureTestKeyTop)
		require.Equal(t, impureTestRootValue(1), value)
		require.Zero(t, evaluations[impureTestKeyK])
		require.Zero(t, evaluations[impureTestKeyL])
		require.Zero(t, hC.restarts)
		require.Equal(t, hitsBefore+1, model_evaluation.DeepEntryLookupsForTesting("Hit"))
	})

	t.Run("EntryOfAnotherKind", func(t *testing.T) {
		// If storage keeps an entry of another kind that was
		// written without an epoch, results can't replace it.
		// As it doesn't provide another value of the key, the
		// evaluation is not superseded.
		storage := newCacheTestStorage()
		hA := newImpureTestHarness(storage, t0)
		hA.build(ctx, t, newImpureTestFunctions(1), impureTestOverrides, impureTestKeyRoot)
		for keyHash := range storage.resultTimestamps {
			require.NoError(t, storage.UpdateTag(ctx, keyHash, cacheTestKeyReference(0)))
		}

		hB := newImpureTestHarness(storage, t0.Add(time.Minute))
		hB.executorUploaders = 2
		value, evaluations := hB.build(ctx, t, newImpureTestFunctions(2), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(2), value)
		require.Zero(t, hB.restarts)
		require.Equal(t, 1, evaluations[impureTestKeyK])
	})

	t.Run("MaximumRestarts", func(t *testing.T) {
		// If the number of restarts is limited, the last
		// attempt completes using its own values, even if it is
		// superseded.
		storage := newCacheTestStorage()
		rt := newImpureRestartTest(t, storage, t0, func(int) {
			// Let every attempt evaluate and write K.
			storage.evictResultTags()
		}, nil)
		rt.h.reportResultTagsSuperseded = true
		rt.h.maximumRestarts = 2
		value, evaluations := rt.h.build(ctx, t, rt.functions(1), impureTestOverrides, impureTestKeyRoot)
		require.Equal(t, impureTestRootValue(1), value)
		require.Equal(t, uint32(2), rt.h.restarts)
		require.Equal(t, 3, evaluations[impureTestKeyK])
		require.Zero(t, rt.h.cancelledEvaluations)
	})
}

func TestRecursiveComputerImpureKeysMultipleRequestedKeys(t *testing.T) {
	// A build may request multiple keys, one of which hits a deep
	// entry for the empty stop set, while another evaluates K. The
	// build must not combine values of K describing different
	// outcomes: either the hit is not used, or the build is
	// restarted, using the value of K that the entry lists.
	ctx := context.Background()
	storage := newCacheTestStorage()
	t0 := time.Unix(1700000000, 0)
	const keyTop2 = cacheTestTopKeyBase + 200
	newFunctions := func(valueOfK uint32, onK func()) map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool) {
		functions := newImpureWholeBuildTestFunctions(valueOfK)
		computeK := functions[impureTestKeyK]
		functions[impureTestKeyK] = func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := computeK(get)
			if ok && onK != nil {
				onK()
			}
			return v, ok
		}
		functions[keyTop2] = func(get func(uint32) (uint32, bool)) (uint32, bool) {
			k, ok := get(impureTestKeyK)
			return 7 * k, ok
		}
		return functions
	}

	// Build P only requests the second key, evaluating K to 2. It
	// writes an entry for the empty stop set for it. Its values of
	// K arrive at storage late.
	hP := newImpureWholeBuildTestHarness(storage, t0)
	hP.holdResultTags = true
	value, _ := hP.build(ctx, t, newFunctions(2, nil), impureTestOverrides, keyTop2)
	require.Equal(t, uint32(14), value)

	// Build X requests both keys, evaluating K to 1. Right after it
	// evaluated K, the values of K of build P arrive. Its own values
	// of K are kept by storage close to it, and arrive later. The
	// hit on the entry of the second key and the value of K that
	// build X computed conflict.
	hX := newImpureWholeBuildTestHarness(storage, t0.Add(time.Minute))
	hX.executorUploaders = 2
	hX.holdResultTags = true
	hX.extraRoots = []uint32{keyTop2}
	var releaseOnce sync.Once
	value, _ = hX.build(ctx, t, newFunctions(1, func() { releaseOnce.Do(hP.releaseResultTags) }), impureTestOverrides, impureTestKeyTop)
	switch value {
	case impureTestRootValue(1):
		require.Equal(t, map[uint32]uint32{keyTop2: 7}, hX.extraValues)
	case impureTestRootValue(2):
		require.Equal(t, map[uint32]uint32{keyTop2: 14}, hX.extraValues)
		require.NotZero(t, hX.restarts)
	default:
		t.Fatalf("Unexpected value %d", value)
	}
}
