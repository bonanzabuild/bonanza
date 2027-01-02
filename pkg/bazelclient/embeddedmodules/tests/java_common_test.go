package tests_test

import (
	"testing"

	"bonanza.build/pkg/starlark/eval"

	"github.com/stretchr/testify/require"
)

func TestJavaCommonCollectNativeDepsDirs(t *testing.T) {
	thread, globals, _ := execBuiltinsCoreFile(t, "exports.bzl", `
def collect(dynamic_library, interface_library):
    def to_file(short_path):
        return struct(
            basename = short_path.rpartition("/")[2],
            short_path = short_path,
        ) if short_path else None

    return builtins_internal_java_common_internal_do_not_use_collect_native_deps_dirs(struct(
        to_list = lambda: [struct(
            dynamic_library = to_file(dynamic_library),
            interface_library = to_file(interface_library),
        )],
    ))
`)
	collect := func(dynamicLibrary, interfaceLibrary string) (eval.Value, error) {
		return eval.Call(thread, globals["collect"], eval.Args{
			Positional: []eval.Value{eval.String(dynamicLibrary), eval.String(interfaceLibrary)},
		})
	}

	for name, params := range map[string]struct {
		dynamicLibrary   string
		interfaceLibrary string
		expected         []eval.Value
	}{
		"Static":            {"", "", nil},
		"Shared":            {"a/b/libc.so", "", []eval.Value{eval.String("a/b")}},
		"Versioned":         {"a/b/libc.so.1.2b", "", []eval.Value{eval.String("a/b")}},
		"RootPackage":       {"libc.dylib", "", []eval.Value{eval.String("")}},
		"InterfaceIgnored":  {"a/b/libc.so", "a/b/libc.ifso", nil},
		"InterfaceIsShared": {"a/b/libc.so", "d/e/libc.so", []eval.Value{eval.String("d/e")}},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := collect(params.dynamicLibrary, params.interfaceLibrary)
			require.NoError(t, err)
			require.Equal(t, params.expected, toSlice(t, thread, result))
		})
	}

	for _, path := range []string{"a/libc.txt", "a/libc.so.x", "a/libc.so.1.", "a/.so.1"} {
		t.Run(path, func(t *testing.T) {
			_, err := collect(path, "")
			require.ErrorContains(t, err, "not a shared library")
		})
	}
}
