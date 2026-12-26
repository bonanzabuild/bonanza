package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalPackage(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for _, input := range []string{
			"@@com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world",
			`@@com_github_buildbarn_bb_storage+//cmd/! "#$%&'()*+,-.;<=>?@[]^_{|}` + "`",
		} {
			canonicalPackage := util.Must(label.NewCanonicalPackage(input))
			assert.Equal(t, input, canonicalPackage.String())
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":                                     "canonical package \"\" must start with \"@@\"",
			"hello":                                "canonical package \"hello\" must start with \"@@\"",
			"//cmd/hello_world":                    "canonical package \"//cmd/hello_world\" must start with \"@@\"",
			"@repo//cmd/hello_world":               "canonical package \"@repo//cmd/hello_world\" must start with \"@@\"",
			"@//cmd/hello_world":                   "canonical package \"@//cmd/hello_world\" must start with \"@@\"",
			"@@//cmd/hello_world":                  "canonical repo name is empty",
			"@@rules_go//go":                       "canonical repo name \"rules_go\" lacks a '+' after the module name",
			"@@com_github_buildbarn_bb_storage+//": "package name is empty",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world:target": "package name \"cmd/hello_world:target\" must not contain ':'",
			"@@com_github_buildbarn_bb_storage+:target":                  "repo \"@@com_github_buildbarn_bb_storage+\" must be followed by \"//\", not \":target\"",
			"@@com_github_buildbarn_bb_storage+/cmd":                     "repo \"@@com_github_buildbarn_bb_storage+\" must be followed by \"//\", not \"/cmd\"",
			"@@com_github_buildbarn_bb_storage+//cmd//hello_world":       "package name \"cmd//hello_world\" contains an empty component",
			"@@com_github_buildbarn_bb_storage+//cmd/./hello_world":      "package name \"cmd/./hello_world\" must not contain component \".\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+//cmd/../hello_world":     "package name \"cmd/../hello_world\" must not contain component \"..\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+//cmd/.../hello_world":    "package name \"cmd/.../hello_world\" must not contain component \"...\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+//cmd/..../hello_world":   "package name \"cmd/..../hello_world\" must not contain component \"....\", as it consists solely of dots",
			"@@com_github_buildbarn_bb_storage+///cmd/hello_world":       "package name \"/cmd/hello_world\" contains an empty component",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world/":       "package name \"cmd/hello_world/\" contains an empty component",
		} {
			_, err := label.NewCanonicalPackage(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("GetCanonicalRepo", func(t *testing.T) {
		for _, input := range []string{
			"@@com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world",
		} {
			canonicalPackage := util.Must(label.NewCanonicalPackage(input))
			assert.Equal(t, "com_github_buildbarn_bb_storage+", canonicalPackage.GetCanonicalRepo().String())
		}
	})

	t.Run("AsCanonicalLabel", func(t *testing.T) {
		for input, targetName := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                  "com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//cmd":             "cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world": "hello_world",
		} {
			canonicalLabel := util.Must(label.NewCanonicalPackage(input)).AsCanonicalLabel()
			assert.Equal(t, input, canonicalLabel.String())
			assert.Equal(t, input, canonicalLabel.GetCanonicalPackage().String())
			assert.Equal(t, targetName, canonicalLabel.GetTargetName().String())
		}
	})

	t.Run("GetPackageName", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                  "",
			"@@com_github_buildbarn_bb_storage+//cmd":             "cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world": "cmd/hello_world",
		} {
			canonicalPackage := util.Must(label.NewCanonicalPackage(input))
			assert.Equal(t, output, canonicalPackage.GetPackageName())
		}
	})

	t.Run("GetPackagePath", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                  ".",
			"@@com_github_buildbarn_bb_storage+//cmd":             "cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world": "cmd/hello_world",
		} {
			canonicalPackage := util.Must(label.NewCanonicalPackage(input))
			assert.Equal(t, output, canonicalPackage.GetPackagePath().GetUNIXString())
		}
	})

	t.Run("GetExternalRelativePath", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@com_github_buildbarn_bb_storage+":                  "com_github_buildbarn_bb_storage+",
			"@@com_github_buildbarn_bb_storage+//cmd":             "com_github_buildbarn_bb_storage+/cmd",
			"@@com_github_buildbarn_bb_storage+//cmd/hello_world": "com_github_buildbarn_bb_storage+/cmd/hello_world",
		} {
			canonicalPackage := util.Must(label.NewCanonicalPackage(input))
			assert.Equal(t, output, canonicalPackage.GetExternalRelativePath().GetUNIXString())
		}
	})

	t.Run("AppendLabel", func(t *testing.T) {
		t.Run("AtRoot", func(t *testing.T) {
			base := util.Must(label.NewCanonicalPackage("@@example+"))
			for input, output := range map[string]string{
				":foo":         "@@example+//:foo",
				"bar:wiz":      "@@example+//bar:wiz",
				"bar/wiz":      "@@example+//:bar/wiz",
				"bar:all":      "@@example+//bar:all",
				":all":         "@@example+//:all",
				"//baz":        "@@example+//baz",
				"//:example+":  "@@example+",
				"@foo/bar/baz": "@@example+//:@foo/bar/baz",
				"@foo:@bar":    "@@example+//@foo:@bar",
			} {
				newLabel, err := base.AppendLabel(input)
				require.NoError(t, err)
				assert.Equal(t, output, newLabel.String())
			}
		})
		t.Run("InsidePackage", func(t *testing.T) {
			base := util.Must(label.NewCanonicalPackage("@@example+//foo"))
			for input, output := range map[string]string{
				":foo":                "@@example+//foo",
				"bar:wiz":             "@@example+//foo/bar:wiz",
				"bar/wiz":             "@@example+//foo:bar/wiz",
				"bar:all":             "@@example+//foo/bar:all",
				":all":                "@@example+//foo:all",
				"//baz":               "@@example+//baz",
				"//:example+":         "@@example+",
				"@@other1+":           "@@other1+",
				"@@other1+//:other1+": "@@other1+",
				"@@other1+//:foo":     "@@other1+//:foo",
				"@other2":             "@other2",
				"@other2//:other2":    "@other2",
				"@other2//:foo":       "@other2//:foo",
			} {
				newLabel, err := base.AppendLabel(input)
				require.NoError(t, err)
				assert.Equal(t, output, newLabel.String())
			}
		})
		t.Run("Invalid", func(t *testing.T) {
			base := util.Must(label.NewCanonicalPackage("@@example+//foo"))
			for input, message := range map[string]string{
				"":               "target name is empty",
				"/foo":           "absolute label \"/foo\" must start with \"@\" or \"//\"",
				"//foo//bar":     "package name \"foo//bar\" contains an empty component",
				"@foo//bar//baz": "package name \"bar//baz\" contains an empty component",
				"@1foo//bar":     "apparent repo name \"1foo\" must start with a letter, not '1'",
				"foo//bar":       "target name \"foo//bar\" contains an empty component",
				"bar:":           "target name is empty",
				"bar:../wiz":     "target name \"../wiz\" must not contain component \"..\", as it is not a valid pathname component",
				"...:all":        "package name \"...\" must not contain component \"...\", as it consists solely of dots",
				"@foo:bar\n":     "target name \"bar\\n\" must not contain '\\n'",
			} {
				_, err := base.AppendLabel(input)
				assert.EqualError(t, err, message, input)
			}
		})
	})

	t.Run("AppendTargetName", func(t *testing.T) {
		require.Equal(
			t,
			"@@example+//:foo",
			util.Must(label.NewCanonicalPackage("@@example+")).
				AppendTargetName(util.Must(label.NewTargetName("foo"))).
				String(),
		)
		require.Equal(
			t,
			"@@example+",
			util.Must(label.NewCanonicalPackage("@@example+")).
				AppendTargetName(util.Must(label.NewTargetName("example+"))).
				String(),
		)
		require.Equal(
			t,
			"@@example+//hello_world:foo",
			util.Must(label.NewCanonicalPackage("@@example+//hello_world")).
				AppendTargetName(util.Must(label.NewTargetName("foo"))).
				String(),
		)
		require.Equal(
			t,
			"@@example+//hello_world",
			util.Must(label.NewCanonicalPackage("@@example+//hello_world")).
				AppendTargetName(util.Must(label.NewTargetName("hello_world"))).
				String(),
		)
	})

	t.Run("AppendTargetPattern", func(t *testing.T) {
		base := util.Must(label.NewCanonicalPackage("@@example+//foo"))
		for input, output := range map[string]string{
			"//foo/bar:wiz":         "@@example+//foo/bar:wiz",
			"//foo/bar":             "@@example+//foo/bar",
			"//foo/bar:bar":         "@@example+//foo/bar",
			"//foo/bar:all":         "@@example+//foo/bar:all",
			"//foo/...":             "@@example+//foo/...",
			"//foo/...:all":         "@@example+//foo/...",
			"//foo/...:*":           "@@example+//foo/...:*",
			"//foo/...:all-targets": "@@example+//foo/...:*",
			"//...":                 "@@example+//...",
			"//:all":                "@@example+//:all",
			":foo":                  "@@example+//foo",
			"bar:wiz":               "@@example+//foo/bar:wiz",
			// According to the Bazel documentation, "bar/wiz"
			// may also expand to @example+//foo/bar/wiz or
			// @example+//foo/bar:wiz, depending on whether
			// those packages exist.
			//
			// This is something we likely do not want to
			// support, as such relative patterns do not have
			// an absolute representation.
			"bar/wiz":     "@@example+//foo:bar/wiz",
			"bar:all":     "@@example+//foo/bar:all",
			":all":        "@@example+//foo:all",
			"...:all":     "@@example+//foo/...",
			"...":         "@@example+//foo/...",
			"bar/...":     "@@example+//foo/bar/...",
			"bar/...:all": "@@example+//foo/bar/...",

			"//all:all":     "@@example+//all:all",
			"//all":         "@@example+//all",
			"@@foo+":        "@@foo+",
			"@@foo+//:foo+": "@@foo+",
			"@@foo+//:bar":  "@@foo+//:bar",
			"@foo":          "@foo",
			"@foo//:foo":    "@foo",
			"@foo//:bar":    "@foo//:bar",
			"@all//:all":    "@all//:all",
			"@@//...":       "@@//...",
		} {
			newLabel, err := base.AppendTargetPattern(input)
			require.NoError(t, err)
			assert.Equal(t, output, newLabel.String())
		}

		for input, message := range map[string]string{
			"":              "target name is empty",
			"/...":          "absolute target pattern \"/...\" must start with \"@\" or \"//\"",
			"...:foo":       "\"...\" may only be followed by \":all\", \":all-targets\" or \":*\", not \":foo\"",
			"bar/...:foo":   "\"...\" may only be followed by \":all\", \":all-targets\" or \":*\", not \":foo\"",
			"//foo/...:foo": "\"...\" may only be followed by \":all\", \":all-targets\" or \":*\", not \":foo\"",
			"@foo//.../bar": "package name \".../bar\" must not contain component \"...\", as it consists solely of dots",
		} {
			_, err := base.AppendTargetPattern(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("AppendPackagePath", func(t *testing.T) {
		t.Run("Invalid", func(t *testing.T) {
			base := util.Must(label.NewCanonicalPackage("@@repo+"))
			for input, message := range map[string]string{
				"":         "package name is empty",
				"foo//bar": "package name \"foo//bar\" contains an empty component",
				"./foo":    "package name \"./foo\" must not contain component \".\", as it consists solely of dots",
				"foo/":     "package name \"foo/\" contains an empty component",
			} {
				_, err := base.AppendPackagePath(input)
				assert.EqualError(t, err, message, input)
			}
		})

		t.Run("Valid", func(t *testing.T) {
			canonicalPackage, err := util.Must(label.NewCanonicalPackage("@@repo+")).AppendPackagePath("foo/bar")
			require.NoError(t, err)
			assert.Equal(t, "@@repo+//foo/bar", canonicalPackage.String())

			canonicalPackage, err = util.Must(label.NewCanonicalPackage("@@repo+//foo")).AppendPackagePath("bar")
			require.NoError(t, err)
			assert.Equal(t, "@@repo+//foo/bar", canonicalPackage.String())
		})
	})

	t.Run("IsAtOrBelow", func(t *testing.T) {
		for _, testCase := range []struct {
			p, other string
			expected bool
		}{
			{"@@repo+", "@@repo+", true},
			{"@@repo+//foo", "@@repo+", true},
			{"@@repo+//foo/bar", "@@repo+", true},
			{"@@repo+//foo", "@@repo+//foo", true},
			{"@@repo+//foo/bar", "@@repo+//foo", true},
			{"@@repo+", "@@repo+//foo", false},
			{"@@repo+//foobar", "@@repo+//foo", false},
			{"@@repo+//bar", "@@repo+//foo", false},
			{"@@repo+x", "@@repo+", false},
			{"@@repo+x//foo", "@@repo+", false},
		} {
			assert.Equal(
				t,
				testCase.expected,
				util.Must(label.NewCanonicalPackage(testCase.p)).IsAtOrBelow(util.Must(label.NewCanonicalPackage(testCase.other))),
				"%s at or below %s", testCase.p, testCase.other,
			)
		}
	})

	t.Run("ToRecursiveTargetPattern", func(t *testing.T) {
		// Target patterns should be convertible back to the
		// package from which they were created.
		for _, input := range []string{
			"@@repo+",
			"@@repo+//foo",
			"@@repo+//foo/bar",
		} {
			t.Run(input, func(t *testing.T) {
				canonicalPackage := util.Must(label.NewCanonicalPackage(input))
				for _, includeFileTargets := range []bool{false, true} {
					basePackage, gotIncludeFileTargets, ok := canonicalPackage.ToRecursiveTargetPattern(includeFileTargets).AsRecursiveTargetPattern()
					require.True(t, ok)
					assert.Equal(t, input, basePackage.String())
					assert.Equal(t, includeFileTargets, gotIncludeFileTargets)
				}
			})
		}

		canonicalPackage := util.Must(label.NewCanonicalPackage("@@repo+"))
		assert.Equal(t, "@@repo+//...", canonicalPackage.ToRecursiveTargetPattern(false).String())
		assert.Equal(t, "@@repo+//...:*", canonicalPackage.ToRecursiveTargetPattern(true).String())

		canonicalPackage = util.Must(label.NewCanonicalPackage("@@repo+//foo"))
		assert.Equal(t, "@@repo+//foo/...", canonicalPackage.ToRecursiveTargetPattern(false).String())
		assert.Equal(t, "@@repo+//foo/...:*", canonicalPackage.ToRecursiveTargetPattern(true).String())
	})

	t.Run("ToTargetsQuery", func(t *testing.T) {
		for input, expected := range map[string][2]string{
			"@@repo+":          {"rules(siblings(@@repo+//:*))", "siblings(@@repo+//:*)"},
			"@@repo+//foo/bar": {"rules(siblings(@@repo+//foo/bar:*))", "siblings(@@repo+//foo/bar:*)"},
		} {
			t.Run(input, func(t *testing.T) {
				canonicalPackage := util.Must(label.NewCanonicalPackage(input))
				for i, includeFileTargets := range []bool{false, true} {
					query := canonicalPackage.ToTargetsQuery(includeFileTargets)
					assert.Equal(t, expected[i], label.QueryToString(query))

					// The query should be in normal form.
					parsed, err := label.NewQuery(expected[i], label.NewCanonicalTargetPattern)
					require.NoError(t, err)
					assert.Equal(t, parsed, query)
				}
			})
		}
	})
}
