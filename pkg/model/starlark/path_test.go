package starlark_test

import (
	"testing"

	"bonanza.build/pkg/label"
	model_starlark "bonanza.build/pkg/model/starlark"
	"bonanza.build/pkg/starlark/eval"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

func TestPathEqualityAndHashing(t *testing.T) {
	root := (*model_starlark.BarePath)(nil)
	newPath := func(components ...string) eval.Value {
		bp := root
		for _, component := range components {
			bp = bp.Append(path.MustNewComponent(component))
		}
		return model_starlark.NewPath(bp, nil)
	}
	predeclared := map[string]eval.Value{
		"root": newPath(),
		"a":    newPath("repo", "BUILD.bazel"),
		"a2":   newPath("repo", "BUILD.bazel"),
		"b":    newPath("repo", "sub", "BUILD.bazel"),
		"repo": newPath("repo"),
	}
	canonicalLabel := util.Must(label.NewCanonicalLabel("@@main+//:test.bzl"))

	t.Run("Success", func(t *testing.T) {
		_, err := execBzlFile(
			newTestThread(t),
			canonicalLabel,
			`
def check(got, want):
    if got != want:
        fail("got %r, want %r" % (got, want))

def test():
    # Paths should be equal if their pathnames are, regardless of how
    # they were obtained.
    check(a == a2, True)
    check(a != a2, False)
    check(a == b, False)
    check(a != b, True)
    check(a == repo, False)
    check(repo == a, False)
    check(repo == root, False)
    check(repo.dirname == root, True)
    check(a.dirname == repo, True)
    check(repo.get_child("sub", "BUILD.bazel") == b, True)

    # Paths are not equal to strings.
    check(a == str(a), False)

    # It should be possible to use paths as dict keys and place them
    # in lists and sets.
    d = {a: "a", b: "b", root: "root"}
    check(d[a2], "a")
    check(d[repo.get_child("sub").get_child("BUILD.bazel")], "b")
    check(d[repo.dirname], "root")
    check(repo in d, False)
    check(str(a) in d, False)
    check(a2 in [b, a], True)
    check(a2 in [b, repo], False)
    check(len(set([a, a2, b])), 2)

test()
`,
			predeclared,
		)
		require.NoError(t, err)
	})

	t.Run("Ordering", func(t *testing.T) {
		// Like in Bazel, paths cannot be ordered.
		for _, expression := range []string{"a < b", "a >= a2", "sorted([a, b])"} {
			_, err := execBzlFile(newTestThread(t), canonicalLabel, "x = "+expression+"\n", predeclared)
			require.ErrorContains(t, err, "path can only be compared for equality", expression)
		}
	})
}
