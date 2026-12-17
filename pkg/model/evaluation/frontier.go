package evaluation

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
)

// FrontierTier describes a tier of a Frontier: a group of key types
// whose keys sit at a similar depth of the build graph (e.g., loading
// or analysis).
type FrontierTier struct {
	Name     string
	KeyTypes []string
}

// Frontier is a set of key types, grouped into tiers, whose keys are
// never nested into the graphlets of their parents. Parents depend on
// keys of these types only through their keys and values, as is the
// case for keys that are overridden. Every path from a key to a key
// of the frontier below it therefore passes through the key's hoisted
// dependencies.
//
// As the frontier affects the shape of every graphlet that is written
// to the cache, the set of key types is identified by a hash that is
// part of ActionTagKeyData. Builders using different sets don't share
// cache entries. The names of tiers are not part of this hash, as
// they don't affect the shape of graphlets.
type Frontier struct {
	tiers    []FrontierTier
	keyTypes map[string]int8
	hash     []byte
}

// maximumFrontierTiers is the maximum number of tiers a Frontier may
// have.
const maximumFrontierTiers = 64

// NewFrontier creates a Frontier, consisting of a list of tiers. Tiers
// are listed from the bottom of the build graph to the top. Nil is
// returned if none of the tiers contain any key types, so that tag
// keys remain identical to the ones of builders without a frontier.
func NewFrontier(tiers []FrontierTier) (*Frontier, error) {
	if len(tiers) > maximumFrontierTiers {
		return nil, fmt.Errorf("frontier has %d tiers, while at most %d are supported", len(tiers), maximumFrontierTiers)
	}
	f := &Frontier{
		tiers:    tiers,
		keyTypes: map[string]int8{},
	}
	tierNames := map[string]struct{}{}
	for i, tier := range tiers {
		if _, ok := tierNames[tier.Name]; ok {
			return nil, fmt.Errorf("multiple tiers are named %#v", tier.Name)
		}
		tierNames[tier.Name] = struct{}{}
		for _, keyType := range tier.KeyTypes {
			if _, ok := f.keyTypes[keyType]; ok {
				return nil, fmt.Errorf("key type %s is part of multiple tiers", keyType)
			}
			f.keyTypes[keyType] = int8(i)
		}
	}
	if len(f.keyTypes) == 0 {
		return nil, nil
	}

	hasher := sha256.New()
	for _, keyType := range slices.Sorted(maps.Keys(f.keyTypes)) {
		hasher.Write([]byte(keyType))
		hasher.Write([]byte{0})
	}
	f.hash = hasher.Sum(nil)
	return f, nil
}

// GetFrontierKeyTypesHash returns a hash of the names of the key
// types of the frontier, which needs to be stored in ActionTagKeyData.
// Nil is returned if no frontier is used.
func (f *Frontier) GetFrontierKeyTypesHash() []byte {
	if f == nil {
		return nil
	}
	return f.hash
}

// getTier returns the index of the tier of a key type, or -1 if the
// key type is not part of the frontier.
func (f *Frontier) getTier(keyTypeName string) int8 {
	if f == nil {
		return -1
	}
	if tier, ok := f.keyTypes[keyTypeName]; ok {
		return tier
	}
	return -1
}
