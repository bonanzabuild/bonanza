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
		} {
			targetName, err := label.NewTargetName(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, input, targetName.String())
				assert.Equal(t, input, targetName.ToComponentPath().GetUNIXString())
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for _, input := range []string{
			"",
			"/a",
			"a/",
			"a//b",
			"a:b",
			// "." and ".." are not valid pathname components.
			".",
			"./a",
			"a/.",
			"a/./b",
			"..",
			"../a",
			"a/..",
			"a/../b",
		} {
			_, err := label.NewTargetName(input)
			assert.Error(t, err, input)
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
