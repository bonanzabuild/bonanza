package graphanalysis_test

import (
	"testing"

	model_evaluation "bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/model/evaluation/graphanalysis"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"

	"github.com/stretchr/testify/require"
)

func TestBuildReplayer(t *testing.T) {
	newOutcomes := func(keys map[graphanalysis.Key]graphanalysis.Outcome) *graphanalysis.Outcomes {
		for key, outcome := range keys {
			outcome.KeyReferences = []uint64{uint64(key), 1000 + uint64(key)}
			keys[key] = outcome
		}
		return &graphanalysis.Outcomes{
			KeyReferenceTypes: []model_evaluation_pb.KeyReferenceType{
				model_evaluation_pb.KeyReferenceType_KEY,
				model_evaluation_pb.KeyReferenceType_ERASED_KEY,
			},
			Keys: keys,
		}
	}
	newOutcome := func(value uint64, dependencies ...graphanalysis.Key) graphanalysis.Outcome {
		return graphanalysis.Outcome{
			ValueReference: value,
			Dependencies:   dependencies,
		}
	}

	// Keys 1 and 6 are inputs. Keys 2, 3 and 7 each depend on one of
	// these, and are all used by key 4. As their graphlets have the
	// same height, key 4 nests them, unless they are part of the set
	// of hoisted keys. Key 5 is requested.
	oldOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
		1: newOutcome(100),
		2: newOutcome(200, 1),
		3: newOutcome(300, 6),
		4: newOutcome(400, 2, 3, 7),
		5: newOutcome(500, 4),
		6: newOutcome(600),
		7: newOutcome(700, 6),
	})
	nestAll := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{})
	hoistKey2 := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
		model_evaluation_pb.KeyReferenceType_ERASED_KEY: {1002},
	}), &graphanalysis.CachePolicy{})
	hoistAll := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
		model_evaluation_pb.KeyReferenceType_KEY: {2, 3, 4, 5, 7},
	}), &graphanalysis.CachePolicy{})

	t.Run("NoChanges", func(t *testing.T) {
		// Every key that is hoisted needs to be looked up. Key 5
		// hoists key 4, as its graphlet is the tallest.
		require.Equal(t, 2, nestAll.CountLookups(oldOutcomes))
		require.Equal(t, 3, hoistKey2.CountLookups(oldOutcomes))
		require.Equal(t, 5, hoistAll.CountLookups(oldOutcomes))
	})

	t.Run("AbsorbedChange", func(t *testing.T) {
		// Key 2 absorbs the change to the input. If it is
		// nested, none of the graphlets can be reused. If it is
		// hoisted, only the graphlet of key 5 can't be.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			2: newOutcome(200, 1),
			3: newOutcome(300, 6),
			4: newOutcome(400, 2, 3, 7),
			5: newOutcome(500, 4),
			6: newOutcome(600),
			7: newOutcome(700, 6),
		})
		require.Equal(t, 5, nestAll.CountLookups(newOutcomes))
		require.Equal(t, 3, hoistKey2.CountLookups(newOutcomes))
		require.Equal(t, 5, hoistAll.CountLookups(newOutcomes))
	})

	t.Run("RemovedKeys", func(t *testing.T) {
		// Key 5 no longer depends on keys 3, 4 and 7. This can only
		// be discovered after observing that these changed.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			2: newOutcome(201, 1),
			5: newOutcome(501, 2),
		})
		require.Equal(t, 5, nestAll.CountLookups(newOutcomes))
		require.Equal(t, 5, hoistAll.CountLookups(newOutcomes))
	})

	t.Run("AddedKeys", func(t *testing.T) {
		// Key 9 was requested, while it was not part of the old
		// build. The graphlet of key 4 can be reused.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(100),
			2: newOutcome(200, 1),
			3: newOutcome(300, 6),
			4: newOutcome(400, 2, 3, 7),
			6: newOutcome(600),
			7: newOutcome(700, 6),
			8: newOutcome(800, 1),
			9: newOutcome(900, 4, 8),
		})
		require.Equal(t, 3, nestAll.CountLookups(newOutcomes))
	})

	t.Run("Chain", func(t *testing.T) {
		// Graphlets of chains of keys should not be nested, as
		// they would become too tall. Each key hoists the one
		// below it, meaning that all of them need to be looked
		// up, even if nothing changed.
		newChain := func(version uint64) *graphanalysis.Outcomes {
			return newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
				1: newOutcome(100),
				2: newOutcome(200, 1),
				3: newOutcome(300, 2),
				4: newOutcome(400, 3),
				5: newOutcome(500+version, 4, 6),
				6: newOutcome(600 + version),
			})
		}
		replayer := graphanalysis.NewBuildReplayer(newChain(0), model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{})
		require.Equal(t, 4, replayer.CountLookups(newChain(0)))
		require.Equal(t, 4, replayer.CountLookups(newChain(1)))
	})

	t.Run("Cycle", func(t *testing.T) {
		// Collisions may cause graphs to contain cycles. These
		// should not cause replaying to hang.
		cyclicOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(100),
			2: newOutcome(200, 1, 3),
			3: newOutcome(300, 2),
			4: newOutcome(400, 3),
		})
		replayer := graphanalysis.NewBuildReplayer(cyclicOutcomes, model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{})
		// The cycle is broken by assuming that key 2 is hoisted
		// from the graphlet of key 3. Keys 2 and 4 hoist key 3.
		require.Equal(t, 3, replayer.CountLookups(cyclicOutcomes))
		// Keys 2 and 3 are no longer present.
		require.Equal(t, 3, replayer.CountLookups(newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			4: newOutcome(401, 1),
		})))
	})

	isLookup := func(keys ...uint64) *model_evaluation.HoistedKeys {
		return model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
			model_evaluation_pb.KeyReferenceType_KEY: keys,
		})
	}

	t.Run("ColdBuildWrites", func(t *testing.T) {
		// Without a previous build, all keys are executed. Every
		// value is written, except those of lookups. Graphlets are
		// written for keys at the top level of the results (key 5
		// and the key 4 it hoists), and for ones that are tall
		// enough. Key 4 nests keys 2, 3 and 7, giving it height 1.
		emptyOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{})
		for _, tc := range []struct {
			cachePolicy                 graphanalysis.CachePolicy
			valuesCount, graphletsCount int
		}{
			{graphanalysis.CachePolicy{}, 5, 5},
			{graphanalysis.CachePolicy{MinimumCachedGraphletHeight: 1}, 5, 2},
			{graphanalysis.CachePolicy{MinimumCachedGraphletHeight: 2, LookupKeys: isLookup(2, 4)}, 3, 2},
		} {
			valuesCount, graphletsCount := graphanalysis.NewBuildReplayer(emptyOutcomes, model_evaluation.NewHoistedKeys(nil), &tc.cachePolicy).CountWrites(oldOutcomes)
			require.Equal(t, tc.valuesCount, valuesCount)
			require.Equal(t, tc.graphletsCount, graphletsCount)
		}

		// Without a set of hoisted keys, graphlets are never
		// written.
		valuesCount, graphletsCount := graphanalysis.NewBuildReplayer(emptyOutcomes, nil, &graphanalysis.CachePolicy{LookupKeys: isLookup(2)}).CountWrites(oldOutcomes)
		require.Equal(t, 4, valuesCount)
		require.Equal(t, 0, graphletsCount)
	})

	t.Run("UncachedGraphlet", func(t *testing.T) {
		// Key 9 is requested instead of key 5, and hoists key 2.
		// Key 2 was nested into the graphlet of key 4 before. If
		// its graphlet was written, it can be reused. Otherwise its
		// graphlet lookup misses, and its value is obtained
		// instead. Its graphlet then needs to be written, as key 2
		// is now at the top level of the results.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(100),
			2: newOutcome(200, 1),
			9: newOutcome(900, 2),
		})
		allGraphlets := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{})
		require.Equal(t, 2, allGraphlets.CountLookups(newOutcomes))
		valuesCount, graphletsCount := allGraphlets.CountWrites(newOutcomes)
		require.Equal(t, 1, valuesCount)
		require.Equal(t, 1, graphletsCount)

		tallGraphlets := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{MinimumCachedGraphletHeight: 1})
		require.Equal(t, 2, tallGraphlets.CountLookups(newOutcomes))
		valuesCount, graphletsCount = tallGraphlets.CountWrites(newOutcomes)
		require.Equal(t, 1, valuesCount)
		require.Equal(t, 2, graphletsCount)

		// If key 2 is a lookup, it has no value either. It is
		// executed, which requires the values of its
		// dependencies.
		lookupGraphlets := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{
			MinimumCachedGraphletHeight: 1,
			LookupKeys:                  isLookup(2),
		})
		require.Equal(t, 2, lookupGraphlets.CountLookups(newOutcomes))
		valuesCount, graphletsCount = lookupGraphlets.CountWrites(newOutcomes)
		require.Equal(t, 1, valuesCount)
		require.Equal(t, 2, graphletsCount)
	})

	t.Run("UncachedNestedGraphlets", func(t *testing.T) {
		// The input of key 2 changes, while key 2 absorbs it. The
		// graphlet of key 4 can't be reused, but its value can,
		// which requires the values of keys 2, 3 and 7. If their
		// graphlets were not written, keys 3 and 7 are obtained
		// by value. As the graphlets of all of these keys have
		// the same height, the number of keys looked up does not
		// change, but fewer graphlets are written.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			2: newOutcome(200, 1),
			3: newOutcome(300, 6),
			4: newOutcome(400, 2, 3, 7),
			5: newOutcome(500, 4),
			6: newOutcome(600),
			7: newOutcome(700, 6),
		})
		allGraphlets := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{})
		require.Equal(t, 5, allGraphlets.CountLookups(newOutcomes))
		valuesCount, graphletsCount := allGraphlets.CountWrites(newOutcomes)
		require.Equal(t, 1, valuesCount)
		require.Equal(t, 2, graphletsCount)

		tallGraphlets := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(nil), &graphanalysis.CachePolicy{MinimumCachedGraphletHeight: 2})
		require.Equal(t, 5, tallGraphlets.CountLookups(newOutcomes))
		valuesCount, graphletsCount = tallGraphlets.CountWrites(newOutcomes)
		require.Equal(t, 1, valuesCount)
		require.Equal(t, 1, graphletsCount)
	})

	t.Run("LookupsWithoutSet", func(t *testing.T) {
		// Without a set of hoisted keys, only values are looked
		// up. Lookups have no values, so they are executed
		// without reading anything from the cache.
		require.Equal(t, 5, graphanalysis.NewBuildReplayer(oldOutcomes, nil, &graphanalysis.CachePolicy{}).CountLookups(oldOutcomes))
		lookups := graphanalysis.NewBuildReplayer(oldOutcomes, nil, &graphanalysis.CachePolicy{LookupKeys: isLookup(2, 3)})
		require.Equal(t, 3, lookups.CountLookups(oldOutcomes))
		valuesCount, graphletsCount := lookups.CountWrites(oldOutcomes)
		require.Equal(t, 0, valuesCount)
		require.Equal(t, 0, graphletsCount)

		// If the input of key 2 changes, key 2 is executed and
		// yields a different value. Keys 4 and 5 then need to be
		// executed as well, and their values are written.
		changed := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			2: newOutcome(201, 1),
			3: newOutcome(300, 6),
			4: newOutcome(401, 2, 3, 7),
			5: newOutcome(500, 4),
			6: newOutcome(600),
			7: newOutcome(700, 6),
		})
		require.Equal(t, 3, lookups.CountLookups(changed))
		valuesCount, graphletsCount = lookups.CountWrites(changed)
		require.Equal(t, 2, valuesCount)
		require.Equal(t, 0, graphletsCount)
	})

	t.Run("RemovedLookup", func(t *testing.T) {
		// Key 4 no longer depends on key 3, which is a lookup.
		// Obtaining the value of key 4 still requires key 3 to be
		// executed, using its old dependencies. As these are
		// unchanged, so is key 3, meaning that the value of key 4
		// can be reused.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(100),
			2: newOutcome(200, 1),
			4: newOutcome(400, 2, 7),
			5: newOutcome(500, 4),
			6: newOutcome(600),
			7: newOutcome(700, 6),
		})
		lookups := graphanalysis.NewBuildReplayer(oldOutcomes, nil, &graphanalysis.CachePolicy{LookupKeys: isLookup(3)})
		require.Equal(t, 4, lookups.CountLookups(newOutcomes))
		valuesCount, graphletsCount := lookups.CountWrites(newOutcomes)
		require.Equal(t, 0, valuesCount)
		require.Equal(t, 0, graphletsCount)
	})
}
