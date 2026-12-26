package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/stretchr/testify/assert"
)

func TestModule(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for _, input := range []string{
			"a",
			"a1",
			"rules_go",
			"a.b-c_d9",
		} {
			module, err := label.NewModule(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, input, module.String())
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":          "module name is empty",
			"Rules_go":  "module name \"Rules_go\" must start with a lowercase letter, not 'R'",
			"1abc":      "module name \"1abc\" must start with a lowercase letter, not '1'",
			"é":         "module name \"é\" must start with a lowercase letter, not 'é'",
			"rules_go_": "module name \"rules_go_\" must end with a lowercase letter or digit, not '_'",
			"rules_Go":  "module name \"rules_Go\" may only contain lowercase letters, digits, '.', '_' and '-', not 'G'",
			"rules+go":  "module name \"rules+go\" may only contain lowercase letters, digits, '.', '_' and '-', not '+'",
			"a\xff":     "module name \"a\\xff\" may only contain lowercase letters, digits, '.', '_' and '-', not byte 0xff",
		} {
			_, err := label.NewModule(input)
			assert.EqualError(t, err, message, input)
		}
	})
}
