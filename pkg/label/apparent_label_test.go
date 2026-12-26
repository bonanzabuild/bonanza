package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApparentLabel(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for input, output := range map[string]string{
			"@foo":           "@foo",
			"@foo//bar:baz":  "@foo//bar:baz",
			"@foo//:foo":     "@foo",
			"@_builtins//:x": "@_builtins//:x",
			"@@a+":           "@@a+",
			"@@a+//:b":       "@@a+//:b",
			"@@//a:b":        "@@//a:b",
			"@@//:a":         "@@//:a",
		} {
			apparentLabel, err := label.NewApparentLabel(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, output, apparentLabel.String(), input)
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":          "apparent label \"\" must start with \"@\"",
			"//a":       "apparent label \"//a\" must start with \"@\"",
			"@":         "apparent repo name is empty",
			"@//a":      "apparent repo name is empty",
			"@@":        "apparent label \"@@\" lacks a canonical repo name or \"//\" after \"@@\"",
			"@@:a":      "apparent label \"@@:a\" lacks a canonical repo name or \"//\" after \"@@\"",
			"@1foo//a":  "apparent repo name \"1foo\" must start with a letter, not '1'",
			"@@foo//a":  "canonical repo name \"foo\" lacks a '+' after the module name",
			"@foo:bar":  "repo \"@foo\" must be followed by \"//\", not \":bar\"",
			"@foo/bar":  "repo \"@foo\" must be followed by \"//\", not \"/bar\"",
			"@foo//":    "package name is empty",
			"@foo//...": "package name \"...\" must not contain component \"...\", as it consists solely of dots",
			"@@//a:":    "target name is empty",
		} {
			_, err := label.NewApparentLabel(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("AsCanonical", func(t *testing.T) {
		t.Run("Failure", func(t *testing.T) {
			for _, input := range []string{
				"@@//:foo",
				"@@//cmd/hello_world",
				"@com_github_buildbarn_bb_storage",
				"@com_github_buildbarn_bb_storage//:foo",
				"@com_github_buildbarn_bb_storage//cmd/hello_world",
			} {
				_, ok := util.Must(label.NewApparentLabel(input)).AsCanonical()
				require.False(t, ok)
			}
		})

		t.Run("Success", func(t *testing.T) {
			for _, input := range []string{
				"@@com_github_buildbarn_bb_storage+",
				"@@com_github_buildbarn_bb_storage+//:foo",
				"@@com_github_buildbarn_bb_storage+//cmd/hello_world",
			} {
				canonicalLabel, ok := util.Must(label.NewApparentLabel(input)).AsCanonical()
				require.True(t, ok)
				assert.Equal(t, input, canonicalLabel.String())
			}
		})
	})

	t.Run("GetApparentRepo", func(t *testing.T) {
		t.Run("Failure", func(t *testing.T) {
			for _, input := range []string{
				"@@//:foo",
				"@@//cmd/hello_world",
				"@@com_github_buildbarn_bb_storage+",
				"@@com_github_buildbarn_bb_storage+//:foo",
				"@@com_github_buildbarn_bb_storage+//cmd/hello_world",
			} {
				_, ok := util.Must(label.NewApparentLabel(input)).GetApparentRepo()
				require.False(t, ok)
			}
		})

		t.Run("Success", func(t *testing.T) {
			for _, input := range []string{
				"@com_github_buildbarn_bb_storage",
				"@com_github_buildbarn_bb_storage//:foo",
				"@com_github_buildbarn_bb_storage//cmd/hello_world",
			} {
				apparentRepo, ok := util.Must(label.NewApparentLabel(input)).GetApparentRepo()
				require.True(t, ok)
				assert.Equal(t, "com_github_buildbarn_bb_storage", apparentRepo.String())
			}
		})
	})

	t.Run("WithCanonicalRepo", func(t *testing.T) {
		toRepo := util.Must(label.NewCanonicalRepo("target+"))

		for input, output := range map[string]string{
			"@rules_go//tests/legacy/info": "@@target+//tests/legacy/info",
			"@rules_go//:rules_go":         "@@target+//:rules_go",
			"@rules_go":                    "@@target+//:rules_go",
			"@rules_go//:target+":          "@@target+",
			"@@//:rules_go":                "@@target+//:rules_go",
			"@@//hello/world":              "@@target+//hello/world",
		} {
			require.Equal(t, output, util.Must(label.NewApparentLabel(input)).WithCanonicalRepo(toRepo).String())
		}
	})

	t.Run("AsResolvedWithError", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@rules_go+//package:target":  "@@[message]//package:target",
			"@rules_go//tests/legacy/info": "@@[message]//tests/legacy/info",
			"@rules_go//:rules_go":         "@@[message]//:rules_go",
			"@rules_go":                    "@@[message]//:rules_go",
			"@rules_go//:target":           "@@[message]//:target",
			"@@//:rules_go":                "@@[message]//:rules_go",
			"@@//hello/world":              "@@[message]//hello/world",
		} {
			require.Equal(t, output, util.Must(label.NewApparentLabel(input)).AsResolvedWithError("message").String())
		}
	})
}
