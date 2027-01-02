package tests_test

import (
	"testing"

	"bonanza.build/pkg/starlark/eval"

	"github.com/stretchr/testify/require"
)

func TestExpandLocationDirectiveEscaping(t *testing.T) {
	thread, globals, _ := execBuiltinsCoreFile(t, "expansion.bzl", `
def expand(function, paths):
    current_label = Label("@@main+//pkg:foo")
    return expand_location_directive(
        current_label,
        {current_label.relative("files"): ([struct(path = path) for path in paths], None)},
        LOCATION_FUNCTIONS,
        function + " files",
    )
`)
	expand := func(t *testing.T, function string, paths ...string) string {
		elements := make([]eval.Value, 0, len(paths))
		for _, path := range paths {
			elements = append(elements, eval.String(path))
		}
		result, err := eval.Call(thread, globals["expand"], eval.Args{
			Positional: []eval.Value{eval.String(function), eval.NewList(elements)},
		})
		require.NoError(t, err)
		return string(result.(eval.String))
	}

	for path, expected := range map[string]string{
		"pkg/a-b_c+d@1.2,%:~": "pkg/a-b_c+d@1.2,%:~",
		"~pkg/a":              "'~pkg/a'",
		"pkg/a b":             "'pkg/a b'",
		"pkg/$a":              "'pkg/$a'",
		"pkg/a'b":             `'pkg/a'\''b'`,
		"pkg/é":               "'pkg/é'",
	} {
		t.Run(path, func(t *testing.T) {
			require.Equal(t, expected, expand(t, "location", path))
		})
	}

	t.Run("Multiple", func(t *testing.T) {
		// Every path is escaped individually. Paths are sorted
		// before they are escaped.
		require.Equal(t, "'pkg/a b' pkg/c", expand(t, "locations", "pkg/c", "pkg/a b"))
	})
}
