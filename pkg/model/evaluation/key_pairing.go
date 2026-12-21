package evaluation

import (
	"cmp"
	"slices"

	"bonanza.build/pkg/storage/object"
)

// PairableKey is a key of an evaluation that needs to be matched up with
// a key of another evaluation using PairKeys().
type PairableKey struct {
	// The reference of the key, obtained by calling
	// model_core.ComputeTopLevelMessageReference().
	KeyReference object.LocalReference
	// The reference that the key would have if all links contained in
	// it were erased, obtained by calling GetErasedKeyReference().
	ErasedKeyReference ErasedKeyReference
	// The name of the type of the key.
	KeyType string
	// Returns strings describing the properties of the key. Keys
	// having more of these in common are considered to be more
	// similar. As obtaining these may be expensive, this function is
	// only called if there are multiple ways in which keys can be
	// paired. It is called at most once.
	GetFeatures func() []string
}

// KeyPair contains the indices of two keys that play the same role in
// their respective evaluations. If a key has no counterpart, the index
// of the other key is set to -1.
type KeyPair struct {
	A, B int
}

const (
	// minimumKeySimilarity is the minimum fraction of features that
	// keys must have in common to be paired, if the type is the only
	// other thing that they have in common.
	minimumKeySimilarity = 0.5

	// maximumKeyComparisons is the maximum number of combinations of
	// keys whose similarity is computed.
	maximumKeyComparisons = 1 << 16
)

// PairKeys matches up keys of two evaluations, so that these can be
// compared with each other. Keys are paired if they are, in decreasing
// order of preference:
//
//  1. Identical.
//  2. Identical, except for the objects to which they refer. For
//     example, keys of the same target having a different configuration.
//  3. Of the same type and similar to each other.
//
// If this leaves multiple ways in which keys can be paired, the ones
// having the most features in common are paired first.
//
// Pairs are returned in the order in which the keys are provided. Keys
// that are only present in the second evaluation are placed at the end.
func PairKeys(a, b []PairableKey) []KeyPair {
	p := keyPairer{
		a:         a,
		b:         b,
		aToB:      newUnpairedIndices(len(a)),
		bToA:      newUnpairedIndices(len(b)),
		featuresA: make([]map[string]int, len(a)),
		featuresB: make([]map[string]int, len(b)),
	}
	pairKeysHavingSameProperty(&p, func(k *PairableKey) object.LocalReference { return k.KeyReference }, 0, true)
	pairKeysHavingSameProperty(&p, func(k *PairableKey) ErasedKeyReference { return k.ErasedKeyReference }, 0, true)
	pairKeysHavingSameProperty(&p, func(k *PairableKey) string { return k.KeyType }, minimumKeySimilarity, false)

	pairs := make([]KeyPair, 0, max(len(a), len(b)))
	for i, j := range p.aToB {
		pairs = append(pairs, KeyPair{A: i, B: j})
	}
	for j, i := range p.bToA {
		if i < 0 {
			pairs = append(pairs, KeyPair{A: -1, B: j})
		}
	}
	return pairs
}

func newUnpairedIndices(count int) []int {
	return slices.Repeat([]int{-1}, count)
}

type keyPairer struct {
	a, b                 []PairableKey
	aToB, bToA           []int
	featuresA, featuresB []map[string]int
}

func (p *keyPairer) pair(i, j int) {
	p.aToB[i] = j
	p.bToA[j] = i
}

func getFeatures(keys []PairableKey, cache []map[string]int, index int) map[string]int {
	if cache[index] == nil {
		features := map[string]int{}
		for _, feature := range keys[index].GetFeatures() {
			features[feature]++
		}
		cache[index] = features
	}
	return cache[index]
}

// pairKeysHavingSameProperty pairs all keys for which this has not been
// done already, and that have a given property in common.
//
// If there are too many keys having the same property to compare all of
// them, they are paired in order if pairInOrder is set, or left unpaired
// otherwise.
func pairKeysHavingSameProperty[T comparable](p *keyPairer, getProperty func(*PairableKey) T, minimumSimilarity float64, pairInOrder bool) {
	unpairedB := map[T][]int{}
	for j := range p.b {
		if p.bToA[j] < 0 {
			property := getProperty(&p.b[j])
			unpairedB[property] = append(unpairedB[property], j)
		}
	}
	unpairedA := map[T][]int{}
	var properties []T
	for i := range p.a {
		if p.aToB[i] < 0 {
			property := getProperty(&p.a[i])
			if len(unpairedB[property]) > 0 {
				if len(unpairedA[property]) == 0 {
					properties = append(properties, property)
				}
				unpairedA[property] = append(unpairedA[property], i)
			}
		}
	}

	for _, property := range properties {
		groupA, groupB := unpairedA[property], unpairedB[property]
		if len(groupA) == 1 && len(groupB) == 1 {
			// There is only one way of pairing these keys.
			p.pair(groupA[0], groupB[0])
		} else if len(groupA)*len(groupB) <= maximumKeyComparisons {
			p.pairMostSimilar(groupA, groupB, minimumSimilarity)
		} else if pairInOrder {
			for i := range min(len(groupA), len(groupB)) {
				p.pair(groupA[i], groupB[i])
			}
		}
	}
}

// pairMostSimilar repeatedly pairs the two keys that are the most
// similar to each other.
func (p *keyPairer) pairMostSimilar(groupA, groupB []int, minimumSimilarity float64) {
	// Features that all keys have in common say nothing about which
	// ones belong together. Ignore these, as they would cause
	// unrelated keys to be considered similar.
	common := map[string]int{}
	first := true
	addFeatures := func(features map[string]int) {
		if first {
			for feature, count := range features {
				common[feature] = count
			}
			first = false
			return
		}
		for feature, count := range common {
			common[feature] = min(count, features[feature])
		}
	}
	for _, i := range groupA {
		addFeatures(getFeatures(p.a, p.featuresA, i))
	}
	for _, j := range groupB {
		addFeatures(getFeatures(p.b, p.featuresB, j))
	}

	type candidate struct {
		similarity float64
		i, j       int
	}
	var candidates []candidate
	for _, i := range groupA {
		for _, j := range groupB {
			similarity := getSimilarity(p.featuresA[i], p.featuresB[j], common)
			if similarity >= minimumSimilarity {
				candidates = append(candidates, candidate{similarity: similarity, i: i, j: j})
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		return cmp.Compare(b.similarity, a.similarity)
	})
	for _, c := range candidates {
		if p.aToB[c.i] < 0 && p.bToA[c.j] < 0 {
			p.pair(c.i, c.j)
		}
	}
}

// getSimilarity returns the fraction of features that two keys have in
// common (i.e., their Sørensen–Dice coefficient), while ignoring ones
// that are shared by all keys.
func getSimilarity(a, b, ignored map[string]int) float64 {
	total, shared := 0, 0
	for feature, countA := range a {
		countA -= ignored[feature]
		total += countA
		shared += min(countA, b[feature]-ignored[feature])
	}
	for feature, countB := range b {
		total += countB - ignored[feature]
	}
	if total == 0 {
		return 0
	}
	return 2 * float64(shared) / float64(total)
}
