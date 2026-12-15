package analysis

import (
	"testing"

	"bonanza.build/pkg/starlark/eval"

	"github.com/stretchr/testify/require"
)

func TestParseWorkspaceStatusValues(t *testing.T) {
	values, err := parseWorkspaceStatusValues("BUILD_EMBED_LABEL release\nSTABLE_SCM_REVISION abc123\nVALUE  with spaces \nEMPTY\nEMPTY2 \n")
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"BUILD_EMBED_LABEL":   "release",
		"STABLE_SCM_REVISION": "abc123",
		"VALUE":               " with spaces ",
		"EMPTY":               "",
		"EMPTY2":              "",
	}, values)

	_, err = parseWorkspaceStatusValues("KEY one\nKEY two\n")
	require.EqualError(t, err, "duplicate key \"KEY\"")

	_, err = parseWorkspaceStatusValues(" leading space\n")
	require.EqualError(t, err, "invalid status line \" leading space\": empty key")
}

func TestWorkspaceStatusTransformSubstitutions(t *testing.T) {
	thread := eval.NewThread(t.Context(), nil)
	returningDict := eval.NewBuiltin("transform", func(thread *eval.Thread, b *eval.Builtin, args eval.Args) (eval.Value, error) {
		dict, ok := args.Positional[0].(eval.Dict)
		require.True(t, ok)
		value, found, err := dict.Get(thread, eval.String("BUILD_TIMESTAMP"))
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, eval.String("12345"), value)

		result := eval.NewDict()
		require.NoError(t, result.SetKey(thread, eval.String("{BUILD_TIMESTAMP}"), eval.String("12345")))
		return result, nil
	})
	substitutions, err := workspaceStatusTransformSubstitutions(thread, returningDict, map[string]string{
		"BUILD_TIMESTAMP": "12345",
	})
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"{BUILD_TIMESTAMP}": []byte("12345")}, substitutions)

	_, err = workspaceStatusTransformSubstitutions(thread, eval.NewBuiltin("transform", func(*eval.Thread, *eval.Builtin, eval.Args) (eval.Value, error) {
		return eval.None, nil
	}), nil)
	require.EqualError(t, err, "transform_func must return a dict")

	_, err = workspaceStatusTransformSubstitutions(thread, eval.NewBuiltin("transform", func(*eval.Thread, *eval.Builtin, eval.Args) (eval.Value, error) {
		return eval.NewDict(), nil
	}), nil)
	require.NoError(t, err)
}
