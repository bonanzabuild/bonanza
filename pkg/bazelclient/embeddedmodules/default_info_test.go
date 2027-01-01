package embeddedmodules_test

import (
	"testing"

	"bonanza.build/pkg/starlark/eval"

	"github.com/stretchr/testify/require"
)

func TestDefaultInfoRunfiles(t *testing.T) {
	thread, globals, builtins := execBuiltinsCoreFile(t, "exports.bzl", `
def get_default_info_runfiles(**kwargs):
    return DefaultInfo(**kwargs).default_runfiles.files.to_list()
`)
	executable := newFile("@@foo+//:tool")
	data := newFile("@@foo+//:data")
	getRunfiles := func(t *testing.T, kwargs ...eval.NamedArg) []eval.Value {
		result, err := eval.Call(thread, globals["get_default_info_runfiles"], eval.Args{Named: kwargs})
		require.NoError(t, err)
		return toSlice(t, thread, result)
	}
	newRunfiles := func(t *testing.T, files ...eval.Value) eval.Value {
		depset, err := eval.Call(thread, builtins["depset"], eval.Args{Positional: []eval.Value{eval.NewList(files)}})
		require.NoError(t, err)
		runfiles, err := eval.Call(thread, globals["runfiles"], eval.Args{Named: []eval.NamedArg{{Name: "files", Value: depset}}})
		require.NoError(t, err)
		return runfiles
	}

	t.Run("NoExecutable", func(t *testing.T) {
		require.Empty(t, getRunfiles(t))
		require.Equal(t, []eval.Value{data}, getRunfiles(
			t,
			eval.NamedArg{Name: "runfiles", Value: newRunfiles(t, data)},
		))
	})

	t.Run("Executable", func(t *testing.T) {
		// Like Bazel, the executable should be part of its own
		// runfiles, even if the rule provides none.
		require.Equal(t, []eval.Value{executable}, getRunfiles(
			t,
			eval.NamedArg{Name: "executable", Value: executable},
		))
		require.ElementsMatch(t, []eval.Value{executable, data}, getRunfiles(
			t,
			eval.NamedArg{Name: "executable", Value: executable},
			eval.NamedArg{Name: "runfiles", Value: newRunfiles(t, data)},
		))
	})

	t.Run("ExecutableAlreadyPresent", func(t *testing.T) {
		// Rules may already add the executable to the runfiles.
		// It should not be present twice.
		require.ElementsMatch(t, []eval.Value{executable, data}, getRunfiles(
			t,
			eval.NamedArg{Name: "executable", Value: executable},
			eval.NamedArg{Name: "runfiles", Value: newRunfiles(t, executable, data)},
		))
	})
}
