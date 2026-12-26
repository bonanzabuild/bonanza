package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/stretchr/testify/assert"
)

func TestApparentRepo(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for _, input := range []string{
			"a",
			"bazel_tools",
			"my-repo.x_y9",
			"_builtins",
		} {
			apparentRepo, err := label.NewApparentRepo(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, input, apparentRepo.String())
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":        "apparent repo name is empty",
			"1foo":    "apparent repo name \"1foo\" must start with a letter, not '1'",
			"_foo":    "apparent repo name \"_foo\" must start with a letter, as only \"_builtins\" may start with '_'",
			"foo+bar": "apparent repo name \"foo+bar\" may only contain letters, digits, '-', '.' and '_', not '+'",
			"foo/bar": "apparent repo name \"foo/bar\" may only contain letters, digits, '-', '.' and '_', not '/'",
		} {
			_, err := label.NewApparentRepo(input)
			assert.EqualError(t, err, message, input)
		}
	})
}
