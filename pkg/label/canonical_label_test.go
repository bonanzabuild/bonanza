package label_test

import (
	"cmp"
	"testing"

	"bonanza.build/pkg/label"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/assert"
)

func TestCanonicalLabel(t *testing.T) {
	t.Run("ValidNormalized", func(t *testing.T) {
		for _, input := range []string{
			"@@com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//:foo",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world:go_default_library",
			`@@com_github_buildbarn_bb_storage+//cmd/! "#$%&'()*+,-.;<=>?@[]^_{|}` + "`",
			`@@com_github_buildbarn_bb_storage+//cmd/ℕ ⊆ ℕ₀ ⊂ ℤ ⊂ ℚ ⊂ ℝ ⊂ ℂ`,
			`@@com_github_buildbarn_bb_storage+//cmd/hello_world:ℕ ⊆ ℕ₀ ⊂ ℤ ⊂ ℚ ⊂ ℝ ⊂ ℂ`,
		} {
			canonicalLabel := util.Must(label.NewCanonicalLabel(input))
			assert.Equal(t, input, canonicalLabel.String())
		}
	})

	t.Run("ValidDenormalized", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+//:com_github_buildbarn_bb_storage+": "@@com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//cmd:cmd":                           "@@com_github_buildbarn_bb_storage+//cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world:hello_world":       "@@com_github_buildbarn_bb_storage+//cmd/hello_world",
		} {
			canonicalLabel := util.Must(label.NewCanonicalLabel(input))
			assert.Equal(t, output, canonicalLabel.String())
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":                                     "canonical label \"\" must start with \"@@\"",
			"hello":                                "canonical label \"hello\" must start with \"@@\"",
			"//cmd/hello_world":                    "canonical label \"//cmd/hello_world\" must start with \"@@\"",
			"@repo//cmd/hello_world":               "canonical label \"@repo//cmd/hello_world\" must start with \"@@\"",
			"@//cmd/hello_world":                   "canonical label \"@//cmd/hello_world\" must start with \"@@\"",
			"@@//cmd/hello_world":                  "canonical repo name is empty",
			"@@Rules_go+//go":                      "module name \"Rules_go\" must start with a lowercase letter, not 'R'",
			"@@com_github_buildbarn_bb_storage+//": "package name is empty",
			"@@com_github_buildbarn_bb_storage+:target":                "repo \"@@com_github_buildbarn_bb_storage+\" must be followed by \"//\", not \":target\"",
			"@@com_github_buildbarn_bb_storage+/cmd":                   "repo \"@@com_github_buildbarn_bb_storage+\" must be followed by \"//\", not \"/cmd\"",
			"@@com_github_buildbarn_bb_storage+//cmd//hello_world":     "package name \"cmd//hello_world\" contains an empty component",
			"@@com_github_buildbarn_bb_storage+//cmd/./hello_world":    "package name \"cmd/./hello_world\" must not contain component \".\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+//cmd/../hello_world":   "package name \"cmd/../hello_world\" must not contain component \"..\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+//cmd/.../hello_world":  "package name \"cmd/.../hello_world\" must not contain component \"...\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+//cmd/..../hello_world": "package name \"cmd/..../hello_world\" must not contain component \"....\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+///cmd/hello_world":     "package name \"/cmd/hello_world\" contains an empty component",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world/":     "package name \"cmd/hello_world/\" contains an empty component",
			"@@com_github_buildbarn_bb_storage+//foo\nbar":             "package name \"foo\\nbar\" must not contain '\\n'",
			"@@com_github_buildbarn_bb_storage+//cmd:":                 "target name is empty",
			"@@com_github_buildbarn_bb_storage+//cmd:.":                "target name \".\" must not contain component \".\", as it is not a valid pathname component",
			"@@com_github_buildbarn_bb_storage+//cmd:..":               "target name \"..\" must not contain component \"..\", as it is not a valid pathname component",
			"@@com_github_buildbarn_bb_storage+//cmd:../hello_world":   "target name \"../hello_world\" must not contain component \"..\", as it is not a valid pathname component",
			"@@com_github_buildbarn_bb_storage+//cmd:hello/../world":   "target name \"hello/../world\" must not contain component \"..\", as it is not a valid pathname component",
			"@@com_github_buildbarn_bb_storage+//:../hello_world":      "target name \"../hello_world\" must not contain component \"..\", as it is not a valid pathname component",
			"@@com_github_buildbarn_bb_storage+//cmd:a\\b":             "target name \"a\\\\b\" must not contain '\\\\'",
			"@@com_github_buildbarn_bb_storage+//cmd:a:b":              "target name \"a:b\" must not contain ':'",
			// Target patterns are not labels.
			"@@com_github_buildbarn_bb_storage+//cmd/...": "package name \"cmd/...\" must not contain component \"...\", as it consists solely of dots",
			// Canonical repo names always contain a "+". This
			// ensures that the fictive repo containing files
			// copied from the repo platform cannot be reached
			// through labels.
			"@@copied_from_repo_platform//:etc/passwd": "canonical repo name \"copied_from_repo_platform\" lacks a '+' after the module name",
		} {
			_, err := label.NewCanonicalLabel(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("GetCanonicalPackage", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                                     "@@com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//:foo":                               "@@com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world":                    "@@com_github_buildbarn_bb_storage+//cmd/hello_world",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world:go_default_library": "@@com_github_buildbarn_bb_storage+//cmd/hello_world",
		} {
			canonicalLabel := util.Must(label.NewCanonicalLabel(input))
			assert.Equal(t, output, canonicalLabel.GetCanonicalPackage().String())
		}
	})

	t.Run("GetTargetName", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                  "com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//:foo":            "foo",
			"@@com_github_buildbarn_bb_storage+//cmd":             "cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world": "hello_world",
		} {
			canonicalLabel := util.Must(label.NewCanonicalLabel(input))
			assert.Equal(t, output, canonicalLabel.GetTargetName().String())
		}
	})

	t.Run("GetExternalRelativePath", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                      "com_github_buildbarn_bb_storage+/com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//:foo":                "com_github_buildbarn_bb_storage+/foo",
			"@@com_github_buildbarn_bb_storage+//cmd":                 "com_github_buildbarn_bb_storage+/cmd/cmd",
			"@@com_github_buildbarn_bb_storage+//cmd:bar":             "com_github_buildbarn_bb_storage+/cmd/bar",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world":     "com_github_buildbarn_bb_storage+/cmd/hello_world/hello_world",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world:baz": "com_github_buildbarn_bb_storage+/cmd/hello_world/baz",
		} {
			canonicalLabel := util.Must(label.NewCanonicalLabel(input))
			assert.Equal(t, output, canonicalLabel.GetExternalRelativePath().GetUNIXString())
		}
	})

	t.Run("GetRepoRelativePath", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                      "com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//:foo":                "foo",
			"@@com_github_buildbarn_bb_storage+//cmd":                 "cmd/cmd",
			"@@com_github_buildbarn_bb_storage+//cmd:bar":             "cmd/bar",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world":     "cmd/hello_world/hello_world",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world:baz": "cmd/hello_world/baz",
		} {
			canonicalLabel := util.Must(label.NewCanonicalLabel(input))
			assert.Equal(t, output, canonicalLabel.GetRepoRelativePath().GetUNIXString())
		}
	})

	t.Run("AsAbsolute", func(t *testing.T) {
		for _, input := range []string{
			"@@com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//:foo",
			"@@com_github_buildbarn_bb_storage+//cmd",
			"@@com_github_buildbarn_bb_storage+//cmd:bar",
		} {
			absoluteLabel := util.Must(label.NewCanonicalLabel(input)).AsAbsolute()
			assert.Equal(t, util.Must(label.NewAbsoluteLabel(input)), absoluteLabel)
		}
	})
}

func TestCanonicalLabelCompare(t *testing.T) {
	// Labels in sorted order. Package paths are compared by their
	// components, and targets in a package precede the targets in
	// its subpackages. Labels with redundant target names (e.g.,
	// "@@a+//foo" for "@@a+//foo:foo") are ordered by their target
	// name.
	labels := []string{
		"@@a+//:z",
		"@@a+//foo:a",
		"@@a+//foo",
		"@@a+//foo:z",
		"@@a+//foo/bar:x",
		"@@a+//foo/bar/baz:x",
		"@@a+//foo/bar-x:x",
		"@@a+//foo/bar2:x",
		"@@a+//foo2:x",
		"@@b+//:a",
	}
	for i, a := range labels {
		for j, b := range labels {
			t.Run(a+" "+b, func(t *testing.T) {
				assert.Equal(
					t,
					cmp.Compare(i, j),
					util.Must(label.NewCanonicalLabel(a)).Compare(util.Must(label.NewCanonicalLabel(b))),
				)
			})
		}
	}
}
