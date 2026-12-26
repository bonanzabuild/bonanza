package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/stretchr/testify/assert"
)

func TestStarlarkIdentifier(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for _, input := range []string{
			"a",
			"_",
			"_foo",
			"Foo9_bar",
		} {
			identifier, err := label.NewStarlarkIdentifier(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, input, identifier.String())
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":        "Starlark identifier is empty",
			"1foo":    "Starlark identifier \"1foo\" must start with a letter or '_', not '1'",
			"foo-bar": "Starlark identifier \"foo-bar\" may only contain letters, digits and '_', not '-'",
			"föo":     "Starlark identifier \"föo\" may only contain letters, digits and '_', not 'ö'",
		} {
			_, err := label.NewStarlarkIdentifier(input)
			assert.EqualError(t, err, message, input)
		}
	})
}
