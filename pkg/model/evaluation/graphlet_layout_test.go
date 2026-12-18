package evaluation_test

import (
	"maps"
	"slices"
	"testing"

	model_evaluation "bonanza.build/pkg/model/evaluation"

	"github.com/stretchr/testify/require"
)

func TestNewGraphletLayout(t *testing.T) {
	type dependency struct {
		height  uint32
		hoisted []int
	}
	// Keys 1 to 9 must always be hoisted.
	getLayout := func(dependencies map[int]dependency, directDependencies ...int) (hoisted, nested []int, height uint32) {
		layout := model_evaluation.NewGraphletLayout(100, directDependencies, &model_evaluation.GraphletLayoutParameters[int]{
			MustHoist: func(key int) bool { return key < 10 },
			GetHoistedDependencies: func(key int) []int {
				return dependencies[key].hoisted
			},
			GetHeight: func(key int) uint32 {
				return dependencies[key].height
			},
		})
		return slices.Sorted(maps.Keys(layout.Hoisted)), slices.Sorted(maps.Keys(layout.Nested)), layout.Height
	}

	t.Run("MustHoist", func(t *testing.T) {
		hoisted, nested, height := getLayout(nil, 1, 2)
		require.Equal(t, []int{1, 2}, hoisted)
		require.Empty(t, nested)
		require.Equal(t, uint32(0), height)
	})

	t.Run("SingleTallest", func(t *testing.T) {
		// The height should remain equal to the one of the
		// tallest dependency.
		dependencies := map[int]dependency{
			10: {height: 4, hoisted: []int{1}},
			11: {height: 3, hoisted: []int{2}},
			12: {height: 0, hoisted: []int{3}},
		}
		hoisted, nested, height := getLayout(dependencies, 10, 11, 12)
		require.Equal(t, []int{2, 3, 10}, hoisted)
		require.Equal(t, []int{11, 12}, nested)
		require.Equal(t, uint32(4), height)
	})

	t.Run("MultipleTallest", func(t *testing.T) {
		// Nesting both increases the height. As this is
		// unavoidable, there is no point in hoisting key 13,
		// which was hoisted from key 12.
		hoisted, nested, height := getLayout(map[int]dependency{
			10: {height: 4, hoisted: []int{1}},
			11: {height: 4, hoisted: []int{12}},
			12: {height: 1, hoisted: []int{13}},
			13: {height: 4, hoisted: []int{2}},
		}, 10, 11)
		require.Equal(t, []int{1, 2}, hoisted)
		require.Equal(t, []int{10, 11, 12, 13}, nested)
		require.Equal(t, uint32(5), height)
	})

	t.Run("ExposedTallest", func(t *testing.T) {
		// Key 10 is initially the tallest one, but nesting key 11
		// exposes one that is even taller.
		hoisted, nested, height := getLayout(map[int]dependency{
			10: {height: 2, hoisted: []int{1}},
			11: {height: 1, hoisted: []int{12}},
			12: {height: 6, hoisted: []int{2}},
		}, 10, 11)
		require.Equal(t, []int{1, 12}, hoisted)
		require.Equal(t, []int{10, 11}, nested)
		require.Equal(t, uint32(3), height)
	})

	t.Run("Chain", func(t *testing.T) {
		// The height should not depend on the length of chains of
		// keys, even if every key in the chain has another
		// dependency that can be nested.
		dependencies := map[int]dependency{
			10: {height: 0, hoisted: []int{1}},
			11: {height: 0, hoisted: []int{2}},
		}
		for key := 12; key < 1000; key++ {
			hoisted, _, height := getLayout(dependencies, key-1, 10)
			dependencies[key] = dependency{height: height, hoisted: hoisted}
		}
		require.Equal(t, uint32(1), dependencies[999].height)
	})

	t.Run("Cycle", func(t *testing.T) {
		// The key itself should neither be hoisted nor nested.
		hoisted, nested, height := getLayout(map[int]dependency{
			10: {height: 0, hoisted: []int{1, 100}},
			11: {height: 0},
		}, 10, 11)
		require.Equal(t, []int{1}, hoisted)
		require.Equal(t, []int{10, 11}, nested)
		require.Equal(t, uint32(1), height)
	})
}
