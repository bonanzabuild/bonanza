package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/assert"
)

func TestTargetName(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for _, input := range []string{
			"a",
			"a/b",
			".a",
			"..a",
			"a..",
			// Components may consist solely of dots, as long
			// as there are more than two.
			"...",
			"a/.../b",
			"a/....",
			// All bytes except ASCII control characters, '/',
			// ':' and '\' are permitted, including C1 control
			// characters.
			"a b",
			"ℕ ⊆ ℕ₀",
			"a\u0080b",
			`!"#$%&'()*+,-.;<=>?@[]^_{|}` + "`~",
		} {
			targetName, err := label.NewTargetName(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, input, targetName.String())
				assert.Equal(t, input, targetName.ToComponentPath().GetUNIXString())
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"":       "target name is empty",
			"/a":     "target name \"/a\" contains an empty component",
			"a/":     "target name \"a/\" contains an empty component",
			"a//b":   "target name \"a//b\" contains an empty component",
			"a:b":    "target name \"a:b\" must not contain ':'",
			"a\\b":   "target name \"a\\\\b\" must not contain '\\\\'",
			"a\nb":   "target name \"a\\nb\" must not contain '\\n'",
			"a\x00b": "target name \"a\\x00b\" must not contain '\\x00'",
			"a\x7fb": "target name \"a\\x7fb\" must not contain '\\x7f'",
			".":      "target name \".\" must not contain component \".\", as it is not a valid pathname component",
			"./a":    "target name \"./a\" must not contain component \".\", as it is not a valid pathname component",
			"a/.":    "target name \"a/.\" must not contain component \".\", as it is not a valid pathname component",
			"a/./b":  "target name \"a/./b\" must not contain component \".\", as it is not a valid pathname component",
			"..":     "target name \"..\" must not contain component \"..\", as it is not a valid pathname component",
			"../a":   "target name \"../a\" must not contain component \"..\", as it is not a valid pathname component",
			"a/..":   "target name \"a/..\" must not contain component \"..\", as it is not a valid pathname component",
			"a/../b": "target name \"a/../b\" must not contain component \"..\", as it is not a valid pathname component",
		} {
			_, err := label.NewTargetName(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("GetSibling", func(t *testing.T) {
		assert.Equal(
			t,
			"A/B",
			util.Must(label.NewTargetName("a")).
				GetSibling(util.Must(label.NewTargetName("A/B"))).
				String(),
		)
		assert.Equal(
			t,
			"a/A/B",
			util.Must(label.NewTargetName("a/b")).
				GetSibling(util.Must(label.NewTargetName("A/B"))).
				String(),
		)
		assert.Equal(
			t,
			"a/b/A/B",
			util.Must(label.NewTargetName("a/b/c")).
				GetSibling(util.Must(label.NewTargetName("A/B"))).
				String(),
		)
	})

	t.Run("ToComponentPath", func(t *testing.T) {
		assert.Equal(
			t,
			path.ComponentPath{
				path.MustNewComponent("a"),
			},
			util.Must(label.NewTargetName("a")).ToComponentPath(),
		)
		assert.Equal(
			t,
			path.ComponentPath{
				path.MustNewComponent("a"),
				path.MustNewComponent("b"),
			},
			util.Must(label.NewTargetName("a/b")).ToComponentPath(),
		)
		assert.Equal(
			t,
			path.ComponentPath{
				path.MustNewComponent("a"),
				path.MustNewComponent("b"),
				path.MustNewComponent("c"),
			},
			util.Must(label.NewTargetName("a/b/c")).ToComponentPath(),
		)
	})
}
