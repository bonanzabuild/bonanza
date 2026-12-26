package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/assert"
)

func TestModuleExtension(t *testing.T) {
	t.Run("GetModuleInstance", func(t *testing.T) {
		assert.Equal(t, "rules_foo+", util.Must(label.NewModuleExtension("rules_foo++abcdef+ext")).GetModuleInstance().String())
		assert.Equal(t, "rules_foo+1.2.3", util.Must(label.NewModuleExtension("rules_foo+1.2.3+abcdef+ext")).GetModuleInstance().String())
		assert.Equal(t, "rules_foo+", util.Must(label.NewModuleExtension("rules_foo++")).GetModuleInstance().String())
		assert.Equal(t, "rules_foo+1.2.3", util.Must(label.NewModuleExtension("rules_foo+1.2.3+")).GetModuleInstance().String())
	})

	t.Run("IsRepoRules", func(t *testing.T) {
		assert.False(t, util.Must(label.NewModuleExtension("rules_foo++abcdef+ext")).IsRepoRules())
		assert.False(t, util.Must(label.NewModuleExtension("rules_foo+1.2.3+abcdef+ext")).IsRepoRules())
		assert.True(t, util.Must(label.NewModuleExtension("rules_foo++")).IsRepoRules())
		assert.True(t, util.Must(label.NewModuleExtension("rules_foo+1.2.3+")).IsRepoRules())
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"rules_foo":               "module extension \"rules_foo\" lacks a '+' after the module name",
			"rules_foo+":              "module extension \"rules_foo+\" lacks a '+' after the module version",
			"rules_foo+1.2.3":         "module extension \"rules_foo+1.2.3\" lacks a '+' after the module version",
			"Rules_foo++":             "module name \"Rules_foo\" must start with a lowercase letter, not 'R'",
			"rules_foo+++":            "module extension hash \"\" must consist of 6 characters, not 0",
			"rules_foo++ext":          "module extension \"rules_foo++ext\" lacks a '+' after the hash",
			"rules_foo++abcdef+":      "Starlark identifier is empty",
			"rules_foo++ABCDEF+ext":   "module extension hash \"ABCDEF\" may only contain lowercase letters and digits 2 to 7, not 'A'",
			"rules_foo++abcde+ext":    "module extension hash \"abcde\" must consist of 6 characters, not 5",
			"rules_foo++abcdef1+ext":  "module extension hash \"abcdef1\" must consist of 6 characters, not 7",
			"rules_foo++abcdef+ext+x": "Starlark identifier \"ext+x\" may only contain letters, digits and '_', not '+'",
		} {
			_, err := label.NewModuleExtension(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("GetRepoRulesModuleExtension", func(t *testing.T) {
		moduleExtension := util.Must(label.NewModuleInstance("rules_foo+")).GetRepoRulesModuleExtension()
		assert.Equal(t, "rules_foo++", moduleExtension.String())
		assert.True(t, moduleExtension.IsRepoRules())
		assert.Equal(t, "rules_foo+++my_repo", moduleExtension.GetCanonicalRepoWithModuleExtension(util.Must(label.NewApparentRepo("my_repo"))).String())
	})
}
