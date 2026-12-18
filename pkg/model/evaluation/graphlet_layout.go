package evaluation

// GraphletLayout describes which evaluations are stored inside the
// graphlet of a key, and which ones are left up to the keys depending on
// it. It is computed by NewGraphletLayout().
type GraphletLayout[TKey comparable] struct {
	// Dependencies whose evaluations are not stored inside the
	// graphlet. Looking up the graphlet requires their values.
	Hoisted map[TKey]struct{}
	// Direct and transitive dependencies whose evaluations are
	// stored inside the graphlet. Their own graphlets may contain
	// even more evaluations.
	Nested map[TKey]struct{}
	// The number of levels of graphlets that are nested inside the
	// graphlet. Graphlets that don't nest any dependencies have
	// height zero.
	Height uint32
}

// GraphletLayoutParameters contains the properties of keys that are
// needed to determine the layout of graphlets.
type GraphletLayoutParameters[TKey comparable] struct {
	// Returns whether a dependency must be hoisted, regardless of
	// the height of its graphlet.
	MustHoist func(key TKey) bool
	// Returns the dependencies that were hoisted from the graphlet
	// of a dependency. Only called if MustHoist() returns false.
	GetHoistedDependencies func(key TKey) []TKey
	// Returns the height of the graphlet of a dependency. Only
	// called if MustHoist() returns false.
	GetHeight func(key TKey) uint32
}

// NewGraphletLayout determines which direct and transitive dependencies
// of a key are hoisted and nested, given the layouts of the graphlets of
// these dependencies.
//
// Nesting a dependency causes the graphlet to become taller than the one
// of the dependency. If this were done unconditionally, long chains of
// dependencies would lead to graphlets that are equally tall. This is
// inefficient, and can cause the maximum height of objects to be
// exceeded. Dependencies whose graphlets are taller than all others are
// therefore hoisted, so that the height does not increase. It only
// increases if there are multiple dependencies having the same maximum
// height, in which case all of them are nested.
func NewGraphletLayout[TKey comparable](key TKey, directDependencies []TKey, parameters *GraphletLayoutParameters[TKey]) GraphletLayout[TKey] {
	layout := GraphletLayout[TKey]{
		Hoisted: map[TKey]struct{}{},
		Nested:  map[TKey]struct{}{},
	}
	undecided := map[TKey]struct{}{}
	add := func(dependencies []TKey) {
		for _, dependency := range dependencies {
			if dependency == key {
				// Cyclic dependency. Neither hoist nor
				// nest it, as storing it once is enough.
			} else if parameters.MustHoist(dependency) {
				layout.Hoisted[dependency] = struct{}{}
			} else if _, ok := layout.Nested[dependency]; !ok {
				undecided[dependency] = struct{}{}
			}
		}
	}
	add(directDependencies)
	for len(undecided) > 0 {
		// Nesting dependencies may expose ones that are even
		// taller. Only hoist the tallest one if there is nothing
		// left to nest.
		var tallest TKey
		tallestHeight, tallestCount := uint32(0), 0
		for dependency := range undecided {
			if height := parameters.GetHeight(dependency); tallestCount == 0 || height > tallestHeight {
				tallest, tallestHeight, tallestCount = dependency, height, 1
			} else if height == tallestHeight {
				tallestCount++
			}
		}
		keepTallest := tallestCount == 1 && tallestHeight >= layout.Height
		if keepTallest && len(undecided) == 1 {
			layout.Hoisted[tallest] = struct{}{}
			break
		}

		toNest := undecided
		undecided = map[TKey]struct{}{}
		if keepTallest {
			delete(toNest, tallest)
			undecided[tallest] = struct{}{}
		}
		for dependency := range toNest {
			layout.Nested[dependency] = struct{}{}
			layout.Height = max(layout.Height, parameters.GetHeight(dependency)+1)
		}
		for dependency := range toNest {
			add(parameters.GetHoistedDependencies(dependency))
		}
	}
	return layout
}
