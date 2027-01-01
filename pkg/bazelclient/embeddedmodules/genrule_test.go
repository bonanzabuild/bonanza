package embeddedmodules_test

import (
	"testing"

	"bonanza.build/pkg/starlark/eval"

	"github.com/stretchr/testify/require"
)

func TestGenruleTools(t *testing.T) {
	thread, globals, _ := execBuiltinsCoreFile(t, "exports.bzl", `
def _new_target(default_info):
    return struct(files = default_info.files, files_to_run = default_info.files_to_run)

def run_genrule(setup, out, src, executable, executable_data, group_a, group_b):
    """Runs genrule() with an executable and a group of files as tools.

    Returns the inputs of the resulting action, and the executables of
    its tools.
    """
    tools = [
        _new_target(DefaultInfo(
            executable = executable,
            files = depset([executable, executable_data]),
        )),
        _new_target(DefaultInfo(files = depset([group_a, group_b]))),
    ]
    actions = []
    _genrule_impl(struct(
        actions = struct(run = lambda **kwargs: actions.append(kwargs)),
        attr = struct(cmd = "", cmd_bash = "", srcs = [], stamp = 0, tools = tools),
        bin_dir = struct(path = "bazel-out/none/bin"),
        expand_location = lambda input, targets: input,
        expand_make_variables = lambda attribute_name, command, additional_substitutions: command,
        file = struct(_genrule_setup = setup),
        files = struct(
            srcs = [src],
            tools = [f for tool in tools for f in tool.files.to_list()],
        ),
        label = struct(package = "", workspace_root = "external/foo+"),
        outputs = struct(outs = [out]),
    ))
    return (
        actions[0]["inputs"],
        [tool.executable for tool in actions[0]["tools"]],
    )
`)

	setup := newFile("@@bazel_tools+//tools/genrule:genrule-setup.sh")
	out := newFile("@@foo+//:out")
	src := newFile("@@foo+//:src")
	executable := newFile("@@foo+//:executable")
	executableData := newFile("@@foo+//:executable_data")
	groupA := newFile("@@foo+//:group_a")
	groupB := newFile("@@foo+//:group_b")
	result, err := eval.Call(thread, globals["run_genrule"], eval.Args{
		Positional: []eval.Value{setup, out, src, executable, executableData, groupA, groupB},
	})
	require.NoError(t, err)

	resultElements := toSlice(t, thread, result)
	require.Len(t, resultElements, 2)

	// The output files of all tools should be available to the
	// action, regardless of whether they provide an executable.
	require.ElementsMatch(
		t,
		[]eval.Value{setup, src, executable, executableData, groupA, groupB},
		toSlice(t, thread, resultElements[0]),
	)

	// Only tools that provide an executable may have runfiles.
	require.Equal(t, []eval.Value{executable}, toSlice(t, thread, resultElements[1]))
}
