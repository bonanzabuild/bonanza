package embeddedmodules_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"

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

func TestFilesToRunProviderRepoMappingManifest(t *testing.T) {
	thread, globals, _ := execBuiltinsCoreFile(t, "exports.bzl", `
def get_repo_mapping_manifest_path(default_info):
    manifest = default_info.files_to_run.repo_mapping_manifest
    return manifest.short_path if manifest else None

def get_for_executable(executable):
    return get_repo_mapping_manifest_path(DefaultInfo(executable = executable))

def get_without_runfiles(executable):
    """Simulates directly referencing a predeclared output."""
    return FilesToRunProvider(
        _runfiles_files = depset(),
        executable = executable,
    ).repo_mapping_manifest
`)
	outputFile := model_starlark.NewFile[object.LocalReference, model_core.ReferenceMetadata](
		model_core.NewSimpleMessage[object.LocalReference](
			protorecord.ToView((&model_starlark_pb.FileBuilder{}).
				SetLabel("@@foo+//bar:tool").
				SetOwner((&model_starlark_pb.File_OwnerBuilder{}).
					SetTargetName("target").
					SetType(model_starlark_pb.File_Owner_FILE).Build()).Build()),
		),
	)
	for name, testCase := range map[string]struct {
		function   string
		executable eval.Value
		expected   eval.Value
	}{
		"NoExecutable":     {"get_for_executable", eval.None, eval.None},
		"OutputFile":       {"get_for_executable", outputFile, eval.String("../foo+/bar/tool.runfiles/_repo_mapping")},
		"PredeclaredFile":  {"get_without_runfiles", outputFile, eval.None},
		"SourceExecutable": {"get_for_executable", newFile("@@foo+//:tool"), eval.None},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := eval.Call(thread, globals[testCase.function], eval.Args{Positional: []eval.Value{testCase.executable}})
			require.NoError(t, err)
			require.Equal(t, testCase.expected, result)
		})
	}
}
