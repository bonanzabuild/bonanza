package evaluation_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	model_core "bonanza.build/pkg/model/core"
	model_encoding "bonanza.build/pkg/model/encoding"
	model_evaluation "bonanza.build/pkg/model/evaluation"
	model_evaluation_cache_pb "bonanza.build/pkg/proto/model/evaluation/cache"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

// recordingKeyedEncoder is a KeyedBinaryEncoder that records the
// decoding parameters of every object it encodes in a
// cacheTestStorage, so that tests can decode the LookupResult messages
// that tags refer to.
type recordingKeyedEncoder struct {
	model_encoding.KeyedBinaryEncoder
	storage *cacheTestStorage
}

func (e recordingKeyedEncoder) EncodeBinary(buf []byte, offset int, parameters []byte) ([]byte, error) {
	encoded, err := e.KeyedBinaryEncoder.EncodeBinary(buf, offset, parameters)
	if err == nil {
		e.storage.lock.Lock()
		e.storage.keyedDecodingParameters[sha256.Sum256(encoded[offset:])] = slices.Clone(parameters)
		e.storage.lock.Unlock()
	}
	return encoded, err
}

// getKeyedDecodingParameters returns the decoding parameters of an
// object that was encoded by the keyed encoder. False is returned if
// the object does not exist, or was encoded by another encoder.
func (s *cacheTestStorage) getKeyedDecodingParameters(reference object.LocalReference) ([]byte, bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	contents, ok := s.objects[reference]
	if !ok {
		return nil, false
	}
	parameters, ok := s.keyedDecodingParameters[sha256.Sum256(contents.GetPayload())]
	return parameters, ok
}

// collectGarbage simulates the expiration of leases. Objects are
// removed, unless they can be reached from a tag that was resolved or
// written since the previous call. Tags are kept, but may refer to
// objects that no longer exist. The number of objects removed is
// returned.
func (s *cacheTestStorage) collectGarbage() int {
	s.lock.Lock()
	defer s.lock.Unlock()
	reachable := map[object.LocalReference]struct{}{}
	var pending []object.LocalReference
	for keyHash := range s.resolvedTags {
		pending = append(pending, s.tags[keyHash])
	}
	for _, keyHash := range s.writes[s.garbageCollected:] {
		pending = append(pending, s.tags[keyHash])
	}
	for len(pending) > 0 {
		reference := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if _, ok := reachable[reference]; ok {
			continue
		}
		reachable[reference] = struct{}{}
		if contents, ok := s.objects[reference]; ok {
			for i := 0; i < reference.GetDegree(); i++ {
				pending = append(pending, contents.GetOutgoingReference(i))
			}
		}
	}
	removed := 0
	for reference := range s.objects {
		if _, ok := reachable[reference]; !ok {
			delete(s.objects, reference)
			removed++
		}
	}
	s.resolvedTags = map[[sha256.Size]byte]struct{}{}
	s.garbageCollected = len(s.writes)
	return removed
}

// storedLookupResult describes the object that a tag refers to.
type storedLookupResult struct {
	reference object.LocalReference
	// The result of the LookupResult, as returned by WhichResult().
	kind int
}

// readLookupResult reads the LookupResult message stored in an object.
func (h *cacheTestHarness) readLookupResult(ctx context.Context, t *testing.T, reference object.LocalReference) (model_core.Message[model_evaluation_cache_pb.LookupResultView, object.LocalReference], bool) {
	parameters, ok := h.storage.getKeyedDecodingParameters(reference)
	if !ok {
		return model_core.Message[model_evaluation_cache_pb.LookupResultView, object.LocalReference]{}, false
	}
	decodable, err := model_core.NewDecodable(reference, parameters)
	require.NoError(t, err)
	lookupResult, err := h.lookupResultReader.ReadObject(ctx, decodable)
	require.NoError(t, err)
	return lookupResult, true
}

// getStoredLookupResults returns, for the provided tags, or every tag
// if nil, the object it refers to and the kind of its LookupResult.
func (h *cacheTestHarness) getStoredLookupResults(ctx context.Context, t *testing.T, tags map[[sha256.Size]byte]struct{}) map[[sha256.Size]byte]storedLookupResult {
	h.storage.lock.Lock()
	references := map[[sha256.Size]byte]object.LocalReference{}
	for keyHash, reference := range h.storage.tags {
		if _, ok := tags[keyHash]; ok || tags == nil {
			references[keyHash] = reference
		}
	}
	h.storage.lock.Unlock()

	results := make(map[[sha256.Size]byte]storedLookupResult, len(references))
	for keyHash, reference := range references {
		lookupResult, ok := h.readLookupResult(ctx, t, reference)
		require.True(t, ok, "Tag refers to an object that is not a LookupResult")
		results[keyHash] = storedLookupResult{
			reference: reference,
			kind:      int(lookupResult.Message.WhichResult()),
		}
	}
	return results
}

// cacheTestDeepFrontier is a frontier consisting of three tiers. Keys
// in the "high" tier have deep entries that stop at the "low" tier.
// Keys in the "top" tier have a whole-build entry, and deep entries
// that stop at the "low" tier, and at both lower tiers.
var cacheTestDeepFrontier = util.Must(model_evaluation.NewFrontier(
	[]model_evaluation.FrontierTier{
		{
			Name:     "low",
			KeyTypes: []string{"google.protobuf.Int64Value"},
		},
		{
			Name:         "high",
			KeyTypes:     []string{"google.protobuf.UInt64Value"},
			DeepStopSets: [][]string{{"low"}},
		},
		{
			Name:         "top",
			KeyTypes:     []string{"google.protobuf.Int32Value"},
			DeepStopSets: [][]string{{}, {"low"}, {"low", "high"}},
		},
	},
))

// deepEntryTestFrontier is a frontier of four tiers, shaped like the
// global frontier of pkg/model/analysis. Keys in the "source" tier have
// no deep entries. Keys in the "low" tier have deep entries that stop
// at the "source" tier and at their own tier, like the execution tier.
// Keys in the "high" tier have deep entries that stop at the "source"
// and "low" tiers, but not their own, like the analysis tier. Keys in
// the "top" tier have a whole-build entry, and entries for each tier
// below them.
var deepEntryTestFrontier = util.Must(model_evaluation.NewFrontier(
	[]model_evaluation.FrontierTier{
		{
			Name:     "source",
			KeyTypes: []string{"google.protobuf.DoubleValue"},
		},
		{
			Name:         "low",
			KeyTypes:     []string{"google.protobuf.Int64Value"},
			DeepStopSets: [][]string{{"source", "low"}},
		},
		{
			Name:         "high",
			KeyTypes:     []string{"google.protobuf.UInt64Value"},
			DeepStopSets: [][]string{{"source", "low"}},
		},
		{
			Name:     "top",
			KeyTypes: []string{"google.protobuf.Int32Value"},
			DeepStopSets: [][]string{
				{},
				{"source"},
				{"source", "low"},
				{"source", "low", "high"},
			},
		},
	},
))

// Keys of the graph used by tests of edits. Keys 1 and 2 are
// overridden. L1 and L2 are part of the "low" tier, H and H2 of the
// "high" tier, and R of the "top" tier. M is not part of the frontier.
// Extra keys are part of the "high" tier, and do not change when the
// overrides change.
const (
	deepEntryEditL1    = cacheTestFrontierKeyBase + 1
	deepEntryEditL2    = cacheTestFrontierKeyBase + 2
	deepEntryEditM     = 50
	deepEntryEditH     = cacheTestDeepFrontierKeyBase + 1
	deepEntryEditH2    = cacheTestDeepFrontierKeyBase + 2
	deepEntryEditExtra = cacheTestDeepFrontierKeyBase + 3
	deepEntryEditR     = cacheTestTopKeyBase + 1
)

// deepEntryEditGraph returns a graph in which changing override 2 changes
// L2, H and R, but not L1, M, H2 or the extra keys:
//
//	R -> H, H2, extra keys
//	H -> M, L2
//	H2, extra keys -> M
//	M -> L1
//	L1 -> 1
//	L2 -> 2
func deepEntryEditGraph(extraKeys int) map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool) {
	sum := func(offset uint32, dependencies ...uint32) func(get func(uint32) (uint32, bool)) (uint32, bool) {
		return func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := offset, true
			for _, dependency := range dependencies {
				vDependency, okDependency := get(dependency)
				v += vDependency
				ok = ok && okDependency
			}
			return v, ok
		}
	}
	functions := map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
		deepEntryEditL1: sum(10, 1),
		deepEntryEditL2: sum(20, 2),
		deepEntryEditM:  sum(1, deepEntryEditL1),
		deepEntryEditH:  sum(100, deepEntryEditM, deepEntryEditL2),
		deepEntryEditH2: sum(200, deepEntryEditM),
	}
	rootDependencies := []uint32{deepEntryEditH, deepEntryEditH2}
	for i := uint32(0); i < uint32(extraKeys); i++ {
		functions[deepEntryEditExtra+i] = sum(300+i, deepEntryEditM)
		rootDependencies = append(rootDependencies, deepEntryEditExtra+i)
	}
	functions[deepEntryEditR] = sum(1000, rootDependencies...)
	return functions
}

// newDeepEntryTestHarness creates a harness using deepEntryTestFrontier,
// and a probe key that is identical across builds, so that builds of
// the same inputs store the same tags.
func newDeepEntryTestHarness(t *testing.T) *cacheTestHarness {
	h := newCacheTestHarness(t)
	h.frontier = deepEntryTestFrontier
	h.probeName = "probe"
	return h
}

func TestRecursiveComputerCacheDeepEntries(t *testing.T) {
	ctx := context.Background()

	// R is part of the "top" tier and depends on override C and on
	// H, which is part of the "high" tier. H depends on X, which is not part of
	// the frontier and depends on L1 and L2, which are part of the
	// "low" tier. L1 and L2 depend on overrides A and B.
	const keyA, keyB, keyC = 1, 2, 3
	const keyX = 101
	const keyR = cacheTestTopKeyBase + 1
	const keyL1, keyL2 = cacheTestFrontierKeyBase + 1, cacheTestFrontierKeyBase + 2
	const keyH = cacheTestDeepFrontierKeyBase + 1
	functions := map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
		keyR: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			c, okC := get(keyC)
			h, okH := get(keyH)
			return c + h, okC && okH
		},
		keyH: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			x, ok := get(keyX)
			return 10 * x, ok
		},
		keyX: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			l1, okL1 := get(keyL1)
			l2, okL2 := get(keyL2)
			return l1 + l2, okL1 && okL2
		},
		keyL1: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			a, ok := get(keyA)
			return a, ok
		},
		keyL2: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			// L2 only depends on whether B is odd.
			b, ok := get(keyB)
			return b % 2, ok
		},
	}
	h := newCacheTestHarness(t)
	h.frontier = cacheTestDeepFrontier

	// build performs a build, returning the value of R, the keys
	// that were evaluated, and the number of tags that were
	// resolved successfully.
	build := func(a, b, c uint32) (uint32, []uint32, int) {
		before := h.storage.tagResolvesFound
		value, evaluations := h.build(ctx, t, functions, map[uint32]uint32{keyA: a, keyB: b, keyC: c}, keyR)
		evaluatedKeys := []uint32{}
		for key := range evaluations {
			evaluatedKeys = append(evaluatedKeys, key)
		}
		slices.Sort(evaluatedKeys)
		return value, evaluatedKeys, h.storage.tagResolvesFound - before
	}

	// The initial build computes everything.
	value, evaluations, _ := build(5, 1, 1000)
	require.Equal(t, uint32(1000+10*(5+1)), value)
	require.Equal(t, []uint32{keyX, keyL1, keyL2, keyH, keyR}, evaluations)

	// Building with identical inputs obtains a hit on the
	// whole-build entry, which is keyed by the values of the
	// overridden keys. That is the only tag that is resolved.
	value, evaluations, resolves := build(5, 1, 1000)
	require.Equal(t, uint32(1000+10*(5+1)), value)
	require.Empty(t, evaluations)
	require.Equal(t, 1, resolves)

	// Changing B in such a way that the value of L2 remains the
	// same causes the whole-build entry to miss. The deep entry
	// of R that stops at the "low" tier yields a hit, meaning that
	// neither H nor X are evaluated.
	value, evaluations, _ = build(5, 3, 1000)
	require.Equal(t, uint32(1000+10*(5+1)), value)
	require.Equal(t, []uint32{keyL2}, evaluations)

	// Changing C causes all deep entries of R to miss, as C is
	// part of every cut. R is recomputed, but H obtains a hit on
	// its own deep entry, meaning that X is not evaluated.
	value, evaluations, _ = build(5, 3, 2000)
	require.Equal(t, uint32(2000+10*(5+1)), value)
	require.Equal(t, []uint32{keyR}, evaluations)

	// Returning to the original inputs yields a hit on the
	// whole-build entry that was written by the first build.
	value, evaluations, resolves = build(5, 1, 1000)
	require.Equal(t, uint32(1000+10*(5+1)), value)
	require.Empty(t, evaluations)
	require.Equal(t, 1, resolves)

	// Changing A changes L1, X and H. Everything above A is
	// recomputed, and results are correct.
	value, evaluations, _ = build(7, 1, 1000)
	require.Equal(t, uint32(1000+10*(7+1)), value)
	require.Equal(t, []uint32{keyX, keyL1, keyH, keyR}, evaluations)
}

// TestRecursiveComputerCacheDeepEntriesStoredTags tests that the tags
// stored by a build do not depend on which deep entries happened to
// yield a hit. For pairs of inputs, it compares the tags written by a
// cold build of the second inputs against a build of the second inputs
// that follows a build of the first inputs, during which some keys
// obtain hits on their deep entries and others don't. No tag of the
// cold build may be missing, and no tag may be written that the cold
// build did not write.
func TestRecursiveComputerCacheDeepEntriesStoredTags(t *testing.T) {
	ctx := context.Background()

	const keyA, keyB, keyC, keyD, keyE, keyF, keyG = 1, 2, 3, 4, 5, 6, 7
	const keyX, keyY = 102, 103
	const keyR = cacheTestTopKeyBase + 1
	const keyL1, keyL2, keyL3, keyL4 = cacheTestFrontierKeyBase + 1, cacheTestFrontierKeyBase + 2, cacheTestFrontierKeyBase + 3, cacheTestFrontierKeyBase + 4
	const keyH1, keyH2, keyH3 = cacheTestDeepFrontierKeyBase + 1, cacheTestDeepFrontierKeyBase + 2, cacheTestDeepFrontierKeyBase + 3
	sum := func(f func(v ...uint32) uint32, dependencies ...uint32) func(get func(uint32) (uint32, bool)) (uint32, bool) {
		return func(get func(uint32) (uint32, bool)) (uint32, bool) {
			values := make([]uint32, 0, len(dependencies))
			ok := true
			for _, dependency := range dependencies {
				v, okDependency := get(dependency)
				values = append(values, v)
				ok = ok && okDependency
			}
			return f(values...), ok
		}
	}
	// R, which is part of the "top" tier, depends on Q. Q has a
	// graph containing tiers "low" (L*) and "high" (H*), keys in
	// "low" and "high" depending on keys in the same tier, and keys
	// that are not part of the frontier (X, Y) in between. Q is
	// either part of the "top" tier itself, or not part of the
	// frontier.
	getFunctions := func(keyQ uint32) map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool) {
		return map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
			keyL1: sum(func(v ...uint32) uint32 { return v[0] }, keyA),
			keyL2: sum(func(v ...uint32) uint32 { return v[0] % 2 }, keyB),
			keyL4: sum(func(v ...uint32) uint32 { return v[0] / 2 }, keyD),
			keyL3: sum(func(v ...uint32) uint32 { return v[0] + v[1]%3 }, keyL4, keyC),
			keyX:  sum(func(v ...uint32) uint32 { return v[0] + v[1] }, keyL1, keyL2),
			keyY:  sum(func(v ...uint32) uint32 { return 2 * v[0] }, keyL3),
			keyH1: sum(func(v ...uint32) uint32 { return 10 * v[0] }, keyX),
			keyH2: sum(func(v ...uint32) uint32 { return v[0] + v[1] }, keyH1, keyY),
			keyH3: sum(func(v ...uint32) uint32 { return v[0] + v[1]%2 }, keyY, keyE),
			keyQ:  sum(func(v ...uint32) uint32 { return v[0] + 1000*v[1] + 100000*v[2] }, keyH2, keyH3, keyF),
			keyR:  sum(func(v ...uint32) uint32 { return (v[0] + v[1]) % 7 }, keyQ, keyG),
		}
	}

	type inputs [7]uint32
	overrides := func(in inputs) map[uint32]uint32 {
		m := map[uint32]uint32{}
		for i, v := range in {
			m[uint32(i+1)] = v
		}
		return m
	}
	target := inputs{5, 1, 1, 8, 1, 3, 4}
	priors := map[string]inputs{
		// Every deep entry of the requested key misses, while
		// the keys in the "high" tier hit theirs.
		"OnlyRequestedKeyChanges": {5, 1, 1, 8, 1, 4, 4},
		// The requested key hits its deep entry that stops at
		// the "low" tier.
		"LowTierUnchanged": {5, 3, 1, 8, 1, 3, 4},
		// The requested key hits its deep entry that stops at
		// both tiers, while H1 misses its own.
		"HighTierUnchanged": {6, 0, 1, 8, 1, 3, 4},
		// L3 is unchanged, while C is not.
		"LowChainUnchanged": {5, 1, 4, 8, 1, 3, 4},
		// H3 is unchanged, while E is not.
		"HighKeyUnchanged":      {5, 1, 1, 8, 3, 3, 4},
		"OverrideOfRootChanges": {5, 1, 1, 8, 1, 3, 5},
		"EverythingChanges":     {7, 2, 2, 10, 2, 5, 6},
	}

	for name, keyQ := range map[string]uint32{
		"OneTopKey":     101,
		"NestedTopKeys": cacheTestTopKeyBase + 2,
	} {
		functions := getFunctions(keyQ)
		run := func(prior *inputs) (map[[sha256.Size]byte]struct{}, map[[sha256.Size]byte]struct{}) {
			h := newCacheTestHarness(t)
			h.frontier = cacheTestDeepFrontier
			h.probeName = "probe"
			if prior != nil {
				h.build(ctx, t, functions, overrides(*prior), keyR)
			}
			writesBefore := len(h.storage.getWrites())
			h.build(ctx, t, functions, overrides(target), keyR)
			written := map[[sha256.Size]byte]struct{}{}
			for _, keyHash := range h.storage.getWrites()[writesBefore:] {
				written[keyHash] = struct{}{}
			}
			stored := map[[sha256.Size]byte]struct{}{}
			h.storage.lock.Lock()
			for keyHash := range h.storage.tags {
				stored[keyHash] = struct{}{}
			}
			h.storage.lock.Unlock()
			return written, stored
		}

		t.Run(name, func(t *testing.T) {
			cold, _ := run(nil)
			coldAgain, _ := run(nil)
			require.Equal(t, cold, coldAgain, "Cold builds store different tags")

			for priorName, prior := range priors {
				t.Run(priorName, func(t *testing.T) {
					written, stored := run(&prior)
					missing, extra := 0, 0
					for keyHash := range cold {
						if _, ok := stored[keyHash]; !ok {
							missing++
						}
					}
					for keyHash := range written {
						if _, ok := cold[keyHash]; !ok {
							extra++
						}
					}
					require.Equal(t, 0, missing, "%d of %d tags of a cold build are missing", missing, len(cold))
					require.Equal(t, 0, extra, "%d tags are written that a cold build does not write", extra)
				})
			}
		})
	}
}

// deepEntryChainGraph returns a chain of n keys of the "high" tier,
// each depending on the previous one through a key that is not part
// of the frontier, and a root of the "top" tier depending on the last
// key of the chain.
func deepEntryChainGraph(n int) (map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool), uint32) {
	const firstHigh, firstIntermediate = cacheTestDeepFrontierKeyBase + 1, 1000
	root := uint32(cacheTestTopKeyBase + 1)
	functions := map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){}
	for i := uint32(0); i < uint32(n); i++ {
		previous := uint32(1)
		if i > 0 {
			previous = firstHigh + i - 1
		}
		functions[firstIntermediate+i] = func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := get(previous)
			return (v*7 + i) % 1000003, ok
		}
		functions[firstHigh+i] = func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := get(firstIntermediate + i)
			return (v + 1) % 1000003, ok
		}
	}
	functions[root] = func(get func(uint32) (uint32, bool)) (uint32, bool) {
		return get(firstHigh + uint32(n) - 1)
	}
	return functions, root
}

// maximumObjectHeight returns the largest height of an object in
// storage.
func (s *cacheTestStorage) maximumObjectHeight() int {
	s.lock.Lock()
	defer s.lock.Unlock()
	height := 0
	for reference := range s.objects {
		height = max(height, reference.GetHeight())
	}
	return height
}

// TestDeepEntryHeight checks that the height of stored objects is
// bounded on graphs with long chains of keys of one tier. Deep entries
// only refer to the deep entries of keys below them that are at most
// 192 high, so that objects are at most 192 high plus the depth of the
// B-tree of covered entries and the chain of finer entries. On this
// graph, that is 193.
func TestDeepEntryHeight(t *testing.T) {
	ctx := context.Background()
	for _, n := range []int{10, 150, 300, 1000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			functions, root := deepEntryChainGraph(n)
			h := newDeepEntryTestHarness(t)
			uncoveredBefore := model_evaluation.DeepEntryWritesForTesting("Uncovered")
			h.build(ctx, t, functions, map[uint32]uint32{1: 1}, root)
			uncovered := model_evaluation.DeepEntryWritesForTesting("Uncovered") - uncoveredBefore
			t.Logf("chain of %d keys: largest object height %d, uncovered references %v", n, h.storage.maximumObjectHeight(), uncovered)
			require.LessOrEqual(t, h.storage.maximumObjectHeight(), 193)
			if n <= 150 {
				require.Zero(t, uncovered)
			} else {
				require.NotZero(t, uncovered)
			}
		})
	}
}

// TestDeepEntryCoverage checks what deep entries keep alive. After a
// no-op build, which only resolves the whole-build entry of R, every
// object that cannot be reached from a tag that the build resolved or
// wrote is removed, as an expiring lease would. An edit then changes
// L2, H and R. Their deep entries all miss, so they are recomputed, as
// is M, which lies between H and L1. L1 and H2, whose deep entries
// hit, are not recomputed, even though the no-op build skipped them.
//
// As a negative control, the same is done without deep entries
// referring to the deep entries of keys below them. L1 and H2 are then
// recomputed as well.
func TestDeepEntryCoverage(t *testing.T) {
	ctx := context.Background()
	functions := deepEntryEditGraph(0)
	run := func(t *testing.T) map[uint32]struct{} {
		h := newDeepEntryTestHarness(t)
		h.build(ctx, t, functions, map[uint32]uint32{1: 1, 2: 2}, deepEntryEditR)
		h.storage.collectGarbage()

		_, evaluations := h.build(ctx, t, functions, map[uint32]uint32{1: 1, 2: 2}, deepEntryEditR)
		require.Empty(t, evaluations)
		require.NotZero(t, h.storage.collectGarbage())

		_, evaluations = h.build(ctx, t, functions, map[uint32]uint32{1: 1, 2: 3}, deepEntryEditR)
		recomputed := map[uint32]struct{}{}
		for key := range evaluations {
			recomputed[key] = struct{}{}
		}
		return recomputed
	}

	t.Run("Covered", func(t *testing.T) {
		evaluations := run(t)
		t.Logf("recomputed after expiry: %v", evaluations)
		require.Equal(t, map[uint32]struct{}{
			deepEntryEditL2: {},
			deepEntryEditH:  {},
			deepEntryEditM:  {},
			deepEntryEditR:  {},
		}, evaluations)
	})

	t.Run("NegativeControl", func(t *testing.T) {
		previous := model_evaluation.SetCoverDeepEntriesForTesting(false)
		defer model_evaluation.SetCoverDeepEntriesForTesting(previous)
		evaluations := run(t)
		t.Logf("recomputed after expiry, without coverage: %v", evaluations)
		require.Contains(t, evaluations, uint32(deepEntryEditL1))
		require.Contains(t, evaluations, uint32(deepEntryEditH2))
	})
}

// TestDeepEntryReferences checks that the outgoing references of every
// stored deep entry are limited to what is permitted: its graphlet entry,
// its list of keys in the cut, deep entries (its next finer one, and
// those of keys below it), and the B-tree nodes holding the latter. In
// particular, deep entries never refer to initial entries, entries
// returning missing dependencies, or the graphlet entries of other
// keys.
func TestDeepEntryReferences(t *testing.T) {
	ctx := context.Background()
	h := newDeepEntryTestHarness(t)
	h.build(ctx, t, deepEntryEditGraph(40), map[uint32]uint32{1: 1, 2: 2}, deepEntryEditR)

	getOutgoingReferences := func(reference object.LocalReference) []object.LocalReference {
		h.storage.lock.Lock()
		defer h.storage.lock.Unlock()
		contents, ok := h.storage.objects[reference]
		require.True(t, ok)
		references := make([]object.LocalReference, 0, reference.GetDegree())
		for i := 0; i < reference.GetDegree(); i++ {
			references = append(references, contents.GetOutgoingReference(i))
		}
		return references
	}

	deepEntries, coveredEntries := 0, 0
	for _, result := range h.getStoredLookupResults(ctx, t, nil) {
		if result.kind != int(model_evaluation_cache_pb.LookupResult_HitDeep_case) {
			continue
		}
		deepEntries++
		counts := map[int]int{}
		pending := getOutgoingReferences(result.reference)
		for len(pending) > 0 {
			reference := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			lookupResult, ok := h.readLookupResult(ctx, t, reference)
			if !ok {
				// A node of the B-tree of covered deep
				// entries. Only covered entries and further
				// nodes may be reached through it.
				pending = append(pending, getOutgoingReferences(reference)...)
				continue
			}
			counts[int(lookupResult.Message.WhichResult())]++
		}
		require.Equal(t, 1, counts[int(model_evaluation_cache_pb.LookupResult_HitGraphlet_case)], "A deep entry must refer to exactly one graphlet entry")
		require.LessOrEqual(t, counts[int(model_evaluation_cache_pb.LookupResult_DeepCutKeys_case)], 1, "A deep entry may only refer to its own list of keys in the cut")
		delete(counts, int(model_evaluation_cache_pb.LookupResult_HitGraphlet_case))
		delete(counts, int(model_evaluation_cache_pb.LookupResult_DeepCutKeys_case))
		coveredEntries += counts[int(model_evaluation_cache_pb.LookupResult_HitDeep_case)]
		delete(counts, int(model_evaluation_cache_pb.LookupResult_HitDeep_case))
		require.Empty(t, counts, "A deep entry refers to advice or values")
	}
	t.Logf("%d deep entries, referring to %d deep entries in total", deepEntries, coveredEntries)
	require.NotZero(t, coveredEntries)
}

// TestDeepEntryConcurrentUploads checks that walks of cuts yield the
// same tags when keys are uploaded by multiple goroutines while
// evaluation is in progress, as builders do.
func TestDeepEntryConcurrentUploads(t *testing.T) {
	ctx := context.Background()
	functions := deepEntryEditGraph(40)
	run := func(t *testing.T, concurrentUploaders int, overrides map[uint32]uint32) map[[sha256.Size]byte]object.LocalReference {
		h := newDeepEntryTestHarness(t)
		h.concurrentUploaders = concurrentUploaders
		h.build(ctx, t, functions, map[uint32]uint32{1: 1, 2: 2}, deepEntryEditR)
		h.build(ctx, t, functions, overrides, deepEntryEditR)
		h.storage.lock.Lock()
		defer h.storage.lock.Unlock()
		return maps.Clone(h.storage.tags)
	}
	for _, overrides := range []map[uint32]uint32{
		{1: 1, 2: 3},
		{1: 4, 2: 2},
	} {
		require.Equal(t, run(t, 0, overrides), run(t, 16, overrides))
	}
}

// TestDeepEntryCutWaitsForUpload checks that a walk of a cut waits for
// a key below it that has not been uploaded yet, and that this does not
// change the tags that are written. R depends on H, which depends on L.
// While R's deep entries are written, the walk of its cut for the stop
// set containing the "low" tier needs H's deep entry. The upload of H
// is held back until that walk has had to wait, which happens exactly
// once.
func TestDeepEntryCutWaitsForUpload(t *testing.T) {
	ctx := context.Background()
	const keyL = cacheTestFrontierKeyBase + 1
	const keyH = cacheTestDeepFrontierKeyBase + 1
	const keyR = cacheTestTopKeyBase + 1
	functions := map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
		keyL: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := get(1)
			return v + 10, ok
		},
		keyH: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := get(keyL)
			return v + 100, ok
		},
		keyR: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := get(keyH)
			return v + 1000, ok
		},
	}
	run := func(t *testing.T, concurrentUploaders int) map[[sha256.Size]byte]object.LocalReference {
		h := newCacheTestHarness(t)
		h.frontier = cacheTestDeepFrontier
		h.probeName = "probe"
		h.concurrentUploaders = concurrentUploaders
		value, _ := h.build(ctx, t, functions, map[uint32]uint32{1: 1}, keyR)
		require.Equal(t, uint32(1111), value)
		h.storage.lock.Lock()
		defer h.storage.lock.Unlock()
		return maps.Clone(h.storage.tags)
	}
	sequential := run(t, 0)

	walkWaited := make(chan struct{})
	var closeWalkWaited sync.Once
	referenceH := cacheTestKeyReference(keyH)
	model_evaluation.SetDeepEntryUploadHooksForTesting(
		func(keyReference object.LocalReference) {
			if keyReference == referenceH {
				select {
				case <-walkWaited:
				case <-time.After(time.Minute):
					t.Error("The walk of the cut of R did not wait for H")
				}
			}
		},
		func(object.LocalReference) {
			closeWalkWaited.Do(func() { close(walkWaited) })
		},
	)
	defer model_evaluation.SetDeepEntryUploadHooksForTesting(nil, nil)
	pendingBefore := model_evaluation.DeepEntryWritesForTesting("CutPending")
	concurrent := run(t, 2)
	require.Equal(t, 1.0, model_evaluation.DeepEntryWritesForTesting("CutPending")-pendingBefore)
	require.Equal(t, sequential, concurrent)
}

// TestDeepEntryValueDependentDependencies checks deep entries of a key
// whose dependencies depend on the value of another dependency. H
// reads S, and then L1 or L2, depending on the value of S. The list of
// keys in the cut that was stored last may therefore contain a key
// that H no longer depends on, and lack one that it does. As the list
// is only advice, this may cause deep entries to miss, but never to
// yield an incorrect value.
func TestDeepEntryValueDependentDependencies(t *testing.T) {
	ctx := context.Background()
	const keyS, keyL1, keyL2 = cacheTestFrontierKeyBase + 1, cacheTestFrontierKeyBase + 2, cacheTestFrontierKeyBase + 3
	const keyH = cacheTestDeepFrontierKeyBase + 1
	functions := map[uint32]func(get func(uint32) (uint32, bool)) (uint32, bool){
		keyS: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			return get(1)
		},
		keyL1: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := get(2)
			return 10 + v, ok
		},
		keyL2: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			v, ok := get(2)
			return 20 + v, ok
		},
		keyH: func(get func(uint32) (uint32, bool)) (uint32, bool) {
			s, ok := get(keyS)
			if !ok {
				return 0, false
			}
			if s%2 == 0 {
				l, ok := get(keyL1)
				return 100*s + l, ok
			}
			l, ok := get(keyL2)
			return 100*s + l, ok
		},
	}
	h := newCacheTestHarness(t)
	h.frontier = cacheTestDeepFrontier

	// build performs a build of H, returning its value, whether H
	// was computed, and the number of lookups of deep entries that
	// yielded a hit and that missed.
	build := func(s uint32) (uint32, bool, float64, float64) {
		hitsBefore := model_evaluation.DeepEntryLookupsForTesting("Hit")
		missesBefore := model_evaluation.DeepEntryLookupsForTesting("Miss")
		value, evaluations := h.build(ctx, t, functions, map[uint32]uint32{1: s, 2: 5}, keyH)
		_, computed := evaluations[keyH]
		return value, computed,
			model_evaluation.DeepEntryLookupsForTesting("Hit") - hitsBefore,
			model_evaluation.DeepEntryLookupsForTesting("Miss") - missesBefore
	}

	// The first build reads L1, and stores a list of keys in the
	// cut containing S and L1.
	value, computed, _, _ := build(2)
	require.Equal(t, uint32(200+15), value)
	require.True(t, computed)

	// Changing S to an odd value makes the stored list contain L1,
	// while H now reads L2. The deep entry misses, and H is
	// recomputed. The list is replaced by one containing S and L2.
	value, computed, hits, misses := build(3)
	require.Equal(t, uint32(300+25), value)
	require.True(t, computed)
	require.Zero(t, hits)
	require.Equal(t, 1.0, misses)

	// Changing S back to its original value makes the stored list
	// contain L2, which H does not read for this value. The deep
	// entry that the first build wrote is therefore missed, even
	// though it matches. The value of H is still correct.
	value, _, hits, misses = build(2)
	require.Equal(t, uint32(200+15), value)
	require.Zero(t, hits)
	require.Equal(t, 1.0, misses)

	// That build stored the list containing S and L1 once more, so
	// the deep entry of the first build now yields a hit.
	value, computed, hits, misses = build(2)
	require.Equal(t, uint32(200+15), value)
	require.False(t, computed)
	require.Equal(t, 1.0, hits)
	require.Zero(t, misses)
}
