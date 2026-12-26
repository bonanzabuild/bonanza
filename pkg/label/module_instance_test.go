package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/stretchr/testify/assert"
)

func TestModuleInstance(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for _, input := range []string{
			"rules_go+",
			"rules_go+0.50.1",
			"rules_go+1.0-rc.3",
		} {
			moduleInstance, err := label.NewModuleInstance(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, input, moduleInstance.String())
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"rules_go":      "module instance \"rules_go\" lacks a '+' after the module name",
			"+1.0":          "module name is empty",
			"Rules_go+":     "module name \"Rules_go\" must start with a lowercase letter, not 'R'",
			"rules_go+01":   "module version identifier \"01\" has a leading zero",
			"rules_go+1..0": "module version \"1..0\" contains an empty identifier",
			// Module instances contain module versions
			// without build identifiers.
			"rules_go+1.0+build": "module version identifier \"0+build\" may only contain letters and digits, not '+'",
		} {
			_, err := label.NewModuleInstance(input)
			assert.EqualError(t, err, message, input)
		}
	})
}
