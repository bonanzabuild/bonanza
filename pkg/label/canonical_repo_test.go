package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalRepo(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for _, input := range []string{
			"rules_go+",
			"rules_go+1.0-rc.3",
			"gazelle++abcdef+go_deps+org_golang_x_lint",
			"gazelle+0.39.1+go2345+go_deps+bazel_gazelle_go_repository_config",
			"rules_foo+++my_repo",
			"rules_foo+++_builtins",
		} {
			canonicalRepo, err := label.NewCanonicalRepo(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, input, canonicalRepo.String())
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":                              "canonical repo name is empty",
			"rules_go":                      "canonical repo name \"rules_go\" lacks a '+' after the module name",
			"Rules_go+":                     "module name \"Rules_go\" must start with a lowercase letter, not 'R'",
			"rules_go+1.0-01":               "module version identifier \"01\" has a leading zero",
			"rules_go+1.0+foo":              "canonical repo name \"rules_go+1.0+foo\" lacks a module extension or '+' between the module instance and the repo name",
			"rules_go+1.0+":                 "canonical repo name \"rules_go+1.0+\" lacks a repo name after the last '+'",
			"rules_foo++":                   "canonical repo name \"rules_foo++\" lacks a repo name after the last '+'",
			"gazelle++abcde+go_deps+x":      "module extension hash \"abcde\" must consist of 6 characters, not 5",
			"rules_foo+++":                  "canonical repo name \"rules_foo+++\" lacks a repo name after the last '+'",
			"rules_foo+++1repo":             "apparent repo name \"1repo\" must start with a letter, not '1'",
			"gazelle++abcdef+go_deps+org/x": "apparent repo name \"org/x\" may only contain letters, digits, '-', '.' and '_', not '/'",
		} {
			_, err := label.NewCanonicalRepo(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("AppendLabel", func(t *testing.T) {
		base := util.Must(label.NewCanonicalRepo("example+"))
		for input, output := range map[string]string{
			"//baz":               "@@example+//baz",
			"//baz:wiz":           "@@example+//baz:wiz",
			"//:foo":              "@@example+//:foo",
			"//baz:baz":           "@@example+//baz",
			"//:example+":         "@@example+",
			"@@other1+":           "@@other1+",
			"@@other1+//:other1+": "@@other1+",
			"@@other1+//:foo":     "@@other1+//:foo",
			"@other2":             "@other2",
			"@other2//:other2":    "@other2",
			"@other2//:foo":       "@other2//:foo",
		} {
			assert.Equal(t, output, base.AppendLabel(util.Must(label.NewAbsoluteLabel(input))).String())
		}
	})

	t.Run("ToComponent", func(t *testing.T) {
		for _, input := range []string{
			"rules_go+",
			"rules_go+1.0-rc.3",
			"gazelle++abcdef+go_deps+org_golang_x_lint",
			"rules_foo+++my_repo",
		} {
			assert.Equal(t, path.MustNewComponent(input), util.Must(label.NewCanonicalRepo(input)).ToComponent())
		}
	})

	t.Run("GetModule", func(t *testing.T) {
		for input, output := range map[string]string{
			"com_github_buildbarn_bb_storage+":                           "com_github_buildbarn_bb_storage",
			"com_github_buildbarn_bb_storage+1.0":                        "com_github_buildbarn_bb_storage",
			"gazelle++abcdef+go_deps+bazel_gazelle_go_repository_config": "gazelle",
		} {
			assert.Equal(t, output, util.Must(label.NewCanonicalRepo(input)).GetModuleInstance().GetModule().String())
		}
	})

	t.Run("GetModuleVersion", func(t *testing.T) {
		t.Run("WithVersion", func(t *testing.T) {
			for input, output := range map[string]string{
				"com_github_buildbarn_bb_storage+1.0":                              "1.0",
				"com_github_buildbarn_bb_storage+1.0-rc.3":                         "1.0-rc.3",
				"gazelle+0.39.1+abcdef+go_deps+bazel_gazelle_go_repository_config": "0.39.1",
			} {
				moduleVersion, ok := util.Must(label.NewCanonicalRepo(input)).GetModuleInstance().GetModuleVersion()
				require.True(t, ok)
				assert.Equal(t, output, moduleVersion.String())
			}
		})

		t.Run("WithoutVersion", func(t *testing.T) {
			for _, input := range []string{
				"com_github_buildbarn_bb_storage+",
				"gazelle++abcdef+go_deps+bazel_gazelle_go_repository_config",
			} {
				_, ok := util.Must(label.NewCanonicalRepo(input)).GetModuleInstance().GetModuleVersion()
				assert.False(t, ok)
			}
		})
	})

	t.Run("GetModuleExtension", func(t *testing.T) {
		t.Run("False", func(t *testing.T) {
			for _, input := range []string{
				"com_github_buildbarn_bb_storage+",
				"com_github_buildbarn_bb_storage+1.0",
			} {
				_, _, ok := util.Must(label.NewCanonicalRepo(input)).GetModuleExtension()
				assert.False(t, ok)
			}
		})

		t.Run("True", func(t *testing.T) {
			moduleExtension, apparentRepo, ok := util.Must(label.NewCanonicalRepo("gazelle++abcdef+go_deps+bazel_gazelle_go_repository_config")).GetModuleExtension()
			require.True(t, ok)
			assert.Equal(t, "gazelle++abcdef+go_deps", moduleExtension.String())
			require.False(t, moduleExtension.IsRepoRules())
			assert.Equal(t, "bazel_gazelle_go_repository_config", apparentRepo.String())

			moduleExtension, apparentRepo, ok = util.Must(label.NewCanonicalRepo("gazelle+0.39.1+abcdef+go_deps+bazel_gazelle_go_repository_config")).GetModuleExtension()
			require.True(t, ok)
			assert.Equal(t, "gazelle+0.39.1+abcdef+go_deps", moduleExtension.String())
			require.False(t, moduleExtension.IsRepoRules())
			assert.Equal(t, "bazel_gazelle_go_repository_config", apparentRepo.String())

			moduleExtension, apparentRepo, ok = util.Must(label.NewCanonicalRepo("rules_foo+++my_repo")).GetModuleExtension()
			require.True(t, ok)
			assert.Equal(t, "rules_foo++", moduleExtension.String())
			assert.True(t, moduleExtension.IsRepoRules())
			assert.Equal(t, "rules_foo+", moduleExtension.GetModuleInstance().String())
			assert.Equal(t, "my_repo", apparentRepo.String())

			moduleExtension, apparentRepo, ok = util.Must(label.NewCanonicalRepo("rules_foo+1.2.3++my_repo")).GetModuleExtension()
			require.True(t, ok)
			assert.Equal(t, "rules_foo+1.2.3+", moduleExtension.String())
			assert.True(t, moduleExtension.IsRepoRules())
			assert.Equal(t, "rules_foo+1.2.3", moduleExtension.GetModuleInstance().String())
			assert.Equal(t, "my_repo", apparentRepo.String())
		})
	})
}
