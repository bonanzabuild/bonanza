package graphanalysis

import (
	"maps"
	"slices"

	model_evaluation "bonanza.build/pkg/model/evaluation"
)

// CachePolicy describes which cache entries builds create. It
// corresponds to the configuration of bonanza_builder and the computer
// it uses.
type CachePolicy struct {
	// The minimum height that graphlets of keys that are not at the
	// top level of the results need to have to be written into the
	// cache (minimum_cached_graphlet_height). If zero, all graphlets
	// are written.
	MinimumCachedGraphletHeight uint32

	// Keys for which computing the value is trivial, meaning that
	// builds neither write nor look up their values (the computer's
	// IsLookup()). If nil, all values are written.
	LookupKeys *model_evaluation.HoistedKeys
}

// BuildReplayer determines which keys need to be looked up to perform a
// build, if the cache only contains the results of a previous build that
// were stored using a given set of hoisted keys and cache policy. This
// makes it possible to determine how well such a set performs, without
// performing any actual builds.
//
// Keys without any dependencies are not counted, as these are provided
// as part of the build, or have a constant value. Dependencies on keys
// having constant values are not part of recordings, even though these
// need to be looked up as well. This means that results are too low, but
// they can be compared with each other.
//
// Replaying terminates if graphs contain cycles due to references
// colliding, though results may be slightly inaccurate.
type BuildReplayer struct {
	oldOutcomes *Outcomes
	hoistedKeys *model_evaluation.HoistedKeys
	cachePolicy CachePolicy

	// For every key, the keys that were hoisted from its graphlet.
	// Reusing the graphlet requires that the values of all of these
	// are unchanged.
	hoistedDependencies map[Key][]Key

	// Keys of the old build whose graphlets were written into the
	// cache.
	cachedGraphlets map[Key]struct{}
}

// graphletLayouts contains the layouts of the graphlets of all keys of
// a build.
type graphletLayouts struct {
	hoistedDependencies map[Key][]Key
	heights             map[Key]uint32
}

// newGraphletLayouts computes the layouts of the graphlets of all keys
// of a build, in the same way as builds do. If no set of hoisted keys is
// provided, all dependencies are hoisted.
func newGraphletLayouts(outcomes *Outcomes, hoistedKeys *model_evaluation.HoistedKeys) graphletLayouts {
	gl := graphletLayouts{
		hoistedDependencies: make(map[Key][]Key, len(outcomes.Keys)),
		heights:             make(map[Key]uint32, len(outcomes.Keys)),
	}
	visiting := map[Key]struct{}{}
	var visit func(key Key)
	visit = func(key Key) {
		if _, ok := gl.heights[key]; ok {
			return
		}
		visiting[key] = struct{}{}
		layout := model_evaluation.NewGraphletLayout(key, outcomes.Keys[key].Dependencies, &model_evaluation.GraphletLayoutParameters[Key]{
			MustHoist: func(dependency Key) bool {
				// Break cycles by assuming that one of
				// the keys is hoisted.
				_, isCyclic := visiting[dependency]
				return isCyclic || isHoistedKey(outcomes, hoistedKeys, dependency)
			},
			GetHoistedDependencies: func(dependency Key) []Key {
				visit(dependency)
				return gl.hoistedDependencies[dependency]
			},
			GetHeight: func(dependency Key) uint32 {
				visit(dependency)
				return gl.heights[dependency]
			},
		})
		gl.hoistedDependencies[key] = slices.Sorted(maps.Keys(layout.Hoisted))
		gl.heights[key] = layout.Height
		delete(visiting, key)
	}
	// Process keys in a fixed order, so that cycles are always broken
	// in the same way.
	for _, key := range slices.Sorted(maps.Keys(outcomes.Keys)) {
		visit(key)
	}
	return gl
}

// isHoistedKey returns whether keys depending on a given key hoist it.
// Keys that are provided as part of the build are always hoisted.
func isHoistedKey(outcomes *Outcomes, hoistedKeys *model_evaluation.HoistedKeys, key Key) bool {
	outcome := outcomes.Keys[key]
	return len(outcome.Dependencies) == 0 || hoistedKeys == nil || containsOutcome(hoistedKeys, outcomes, &outcome)
}

// containsOutcome returns whether any of the references of a key is
// contained in a set.
func containsOutcome(keys *model_evaluation.HoistedKeys, outcomes *Outcomes, outcome *Outcome) bool {
	for i, reference := range outcome.KeyReferences {
		if keys.Contains(outcomes.KeyReferenceTypes[i], reference) {
			return true
		}
	}
	return false
}

// getCachedGraphlets returns the keys of a build whose graphlets are
// written into the cache. These are the keys at the top level of the
// results (the requested keys, the keys hoisted from their graphlets,
// and keys that are always hoisted), and keys whose graphlets are tall
// enough.
func (gl *graphletLayouts) getCachedGraphlets(outcomes *Outcomes, hoistedKeys *model_evaluation.HoistedKeys, cachePolicy *CachePolicy) map[Key]struct{} {
	cachedGraphlets := map[Key]struct{}{}
	if hoistedKeys == nil {
		// All dependencies are hoisted, meaning that graphlets
		// are neither written nor looked up.
		return cachedGraphlets
	}
	var addTopLevel func(key Key)
	addTopLevel = func(key Key) {
		if _, ok := cachedGraphlets[key]; !ok {
			cachedGraphlets[key] = struct{}{}
			for _, dependency := range gl.hoistedDependencies[key] {
				addTopLevel(dependency)
			}
		}
	}
	for _, key := range outcomes.GetRoots() {
		addTopLevel(key)
	}
	for key := range outcomes.Keys {
		if isHoistedKey(outcomes, hoistedKeys, key) {
			addTopLevel(key)
		}
	}
	for key, height := range gl.heights {
		if height >= cachePolicy.MinimumCachedGraphletHeight {
			cachedGraphlets[key] = struct{}{}
		}
	}
	return cachedGraphlets
}

// NewBuildReplayer creates a BuildReplayer that assumes that the cache
// contains the entries that the provided outcomes yield under a cache
// policy. If no set of hoisted keys is provided, all dependencies are
// hoisted, and builds only look up values. The outcomes may not be
// modified afterwards.
func NewBuildReplayer(oldOutcomes *Outcomes, hoistedKeys *model_evaluation.HoistedKeys, cachePolicy *CachePolicy) *BuildReplayer {
	gl := newGraphletLayouts(oldOutcomes, hoistedKeys)
	return &BuildReplayer{
		oldOutcomes:         oldOutcomes,
		hoistedKeys:         hoistedKeys,
		cachePolicy:         *cachePolicy,
		hoistedDependencies: gl.hoistedDependencies,
		cachedGraphlets:     gl.getCachedGraphlets(oldOutcomes, hoistedKeys, cachePolicy),
	}
}

// isLookup returns whether builds neither write nor look up the value
// of a key, according to the cache policy. Keys and their references
// are the same in all builds.
func (br *BuildReplayer) isLookup(outcome *Outcome) bool {
	return br.cachePolicy.LookupKeys != nil && containsOutcome(br.cachePolicy.LookupKeys, br.oldOutcomes, outcome)
}

// hasCachedGraphlet returns whether the cache contains the graphlet of a
// key of the old build.
func (br *BuildReplayer) hasCachedGraphlet(key Key) bool {
	_, ok := br.cachedGraphlets[key]
	return ok
}

// usesGraphlets returns whether builds look up graphlets, which is the
// case if a set of hoisted keys is provided.
func (br *BuildReplayer) usesGraphlets() bool {
	return br.hoistedKeys != nil
}

// replayedKey contains the way in which the value of a key is obtained
// when replaying a build.
type replayedKey int

const (
	// The graphlet of the key is obtained from the cache.
	replayedKeyGraphletHit replayedKey = iota
	// The value of the key is obtained from the cache.
	replayedKeyValueHit
	// The key is executed.
	replayedKeyExecuted
)

// replay determines how the values of keys are obtained when performing
// a new build. Only keys having dependencies are returned.
//
// To look up a key, its graphlet is looked up first. This requires that
// the values of the keys that were hoisted from its graphlet are known.
// These are therefore looked up as well. If no graphlet was written or
// any of these changed, the same is done for its direct dependencies,
// as it may still be possible to reuse just the value. If that fails,
// the key is executed, which requires the values of its current
// dependencies. Lookups are executed instead of looking up their
// values. Lookups that are no longer part of the build are executed
// using their old dependencies, yielding the same value if those are
// unchanged.
func (br *BuildReplayer) replay(newOutcomes *Outcomes) map[Key]replayedKey {
	replayedKeys := map[Key]replayedKey{}
	var queue []Key
	lookUp := func(keys []Key) {
		for _, key := range keys {
			if _, ok := replayedKeys[key]; ok {
				continue
			}
			outcome, ok := newOutcomes.Keys[key]
			if !ok {
				outcome = br.oldOutcomes.Keys[key]
			}
			if len(outcome.Dependencies) > 0 {
				replayedKeys[key] = replayedKeyExecuted
				queue = append(queue, key)
			}
		}
	}

	// Keys may only be part of the old build. As no new value is
	// available for these, they can only be considered to be
	// unchanged if they can be obtained from the cache.
	removedKeysUnchanged := map[Key]bool{}
	var areUnchanged func(keys []Key) bool
	isUnchanged := func(key Key) bool {
		if _, ok := newOutcomes.Keys[key]; ok {
			return isValueUnchanged(br.oldOutcomes, newOutcomes, key)
		}
		oldOutcome := br.oldOutcomes.Keys[key]
		if len(oldOutcome.Dependencies) == 0 {
			return false
		}
		unchanged, ok := removedKeysUnchanged[key]
		if !ok {
			// Prevent infinite recursion in case of cycles.
			removedKeysUnchanged[key] = false
			unchanged = (br.hasCachedGraphlet(key) && areUnchanged(br.hoistedDependencies[key])) ||
				areUnchanged(oldOutcome.Dependencies)
			removedKeysUnchanged[key] = unchanged
		}
		return unchanged
	}
	areUnchanged = func(keys []Key) bool {
		for _, key := range keys {
			if !isUnchanged(key) {
				return false
			}
		}
		return true
	}

	lookUp(newOutcomes.GetRoots())
	for len(queue) > 0 {
		key := queue[len(queue)-1]
		queue = queue[:len(queue)-1]

		newOutcome, inNewOutcomes := newOutcomes.Keys[key]
		if oldOutcome, ok := br.oldOutcomes.Keys[key]; ok {
			if br.hasCachedGraphlet(key) {
				hoistedDependencies := br.hoistedDependencies[key]
				lookUp(hoistedDependencies)
				if areUnchanged(hoistedDependencies) {
					replayedKeys[key] = replayedKeyGraphletHit
					continue
				}
			}
			if !br.isLookup(&oldOutcome) {
				lookUp(oldOutcome.Dependencies)
				if areUnchanged(oldOutcome.Dependencies) {
					replayedKeys[key] = replayedKeyValueHit
					continue
				}
			} else if !inNewOutcomes {
				lookUp(oldOutcome.Dependencies)
				continue
			}
		}
		lookUp(newOutcome.Dependencies)
	}
	return replayedKeys
}

// getOutcome returns the outcome of a key that is part of either the
// new or the old build.
func (br *BuildReplayer) getOutcome(newOutcomes *Outcomes, key Key) *Outcome {
	if outcome, ok := newOutcomes.Keys[key]; ok {
		return &outcome
	}
	outcome := br.oldOutcomes.Keys[key]
	return &outcome
}

// CountLookups returns the number of keys that need to be looked up to
// perform a new build. Keys are looked up if any cache entry is read
// for them. If graphlets are used, this includes keys for which the
// graphlet lookup is certain to miss.
func (br *BuildReplayer) CountLookups(newOutcomes *Outcomes) int {
	count := 0
	for key := range br.replay(newOutcomes) {
		if br.usesGraphlets() || !br.isLookup(br.getOutcome(newOutcomes, key)) {
			count++
		}
	}
	return count
}

// CountWrites returns the number of values and graphlets that are
// written into the cache when performing a new build. These are the
// entries of keys that are not obtained from the cache, and are
// permitted by the cache policy.
func (br *BuildReplayer) CountWrites(newOutcomes *Outcomes) (valuesCount, graphletsCount int) {
	gl := newGraphletLayouts(newOutcomes, br.hoistedKeys)
	cachedGraphlets := gl.getCachedGraphlets(newOutcomes, br.hoistedKeys, &br.cachePolicy)
	for key, replayedKey := range br.replay(newOutcomes) {
		outcome, ok := newOutcomes.Keys[key]
		if !ok || replayedKey == replayedKeyGraphletHit {
			continue
		}
		if replayedKey == replayedKeyExecuted && !br.isLookup(&outcome) {
			valuesCount++
		}
		if _, ok := cachedGraphlets[key]; ok {
			graphletsCount++
		}
	}
	return valuesCount, graphletsCount
}

// countMinimumLookups returns the number of keys that need to be looked
// up to perform a new build, regardless of which keys are hoisted. These
// are the keys that were requested, the ones that need to be executed
// again, and the dependencies of the latter, as their values need to be
// known.
func countMinimumLookups(oldOutcomes, newOutcomes *Outcomes) int {
	lookups := map[Key]struct{}{}
	lookUp := func(key Key) {
		if len(newOutcomes.Keys[key].Dependencies) > 0 {
			lookups[key] = struct{}{}
		}
	}
	for _, key := range newOutcomes.GetRoots() {
		lookUp(key)
	}
	for key, newOutcome := range newOutcomes.Keys {
		_, ok := oldOutcomes.Keys[key]
		if !ok || slices.ContainsFunc(newOutcome.Dependencies, func(dependency Key) bool {
			return !isValueUnchanged(oldOutcomes, newOutcomes, dependency)
		}) {
			lookUp(key)
			for _, dependency := range newOutcome.Dependencies {
				lookUp(dependency)
			}
		}
	}
	return len(lookups)
}

// isValueUnchanged returns whether a key that is part of a new build was
// also part of the old one, and had the same value.
func isValueUnchanged(oldOutcomes, newOutcomes *Outcomes, key Key) bool {
	oldOutcome, ok := oldOutcomes.Keys[key]
	return ok && oldOutcome.ValueReference == newOutcomes.Keys[key].ValueReference
}
