package jobserver

import (
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAllocate(t *testing.T) {
	const all = math.MaxInt

	for name, test := range map[string]struct {
		tokens  int
		given   []int
		demand  []int
		targets []int
	}{
		"NoActions":     {15, nil, nil, nil},
		"NoTokens":      {0, []int{3, 0}, []int{all, all}, []int{0, 0}},
		"SingleBusy":    {15, []int{4}, []int{all}, []int{15}},
		"SingleIdle":    {15, []int{15}, []int{1}, []int{15}},
		"EqualShares":   {14, []int{14, 0}, []int{all, all}, []int{7, 7}},
		"IdleKeepsOne":  {14, []int{7, 7}, []int{all, 1}, []int{13, 1}},
		"FewTokens":     {2, []int{0, 1, 0, 1}, []int{all, all, all, all}, []int{0, 1, 0, 1}},
		"RemainderKept": {15, []int{7, 8}, []int{all, all}, []int{7, 8}},
		"SpareTokens":   {14, []int{7, 7}, []int{5, 1}, []int{7, 7}},
	} {
		t.Run(name, func(t *testing.T) {
			var members []*member
			for i, given := range test.given {
				members = append(members, &member{given: given, demand: test.demand[i], target: -1})
			}
			allocate(test.tokens, slices.Clone(members))
			var targets []int
			for _, m := range members {
				targets = append(targets, m.target)
			}
			require.Equal(t, test.targets, targets)
		})
	}
}
