package starlark_test

import (
	"testing"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/unpack"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestNonConfigurableSelectUnpackerInto(t *testing.T) {
	unpacker := model_starlark.NewNonConfigurableSelectUnpackerInto[object.LocalReference, model_core.CreatedObjectTree](unpack.String)
	thread := eval.NewThread(t.Context(), eval.Universe())

	t.Run("Value", func(t *testing.T) {
		// Plain values should be converted to a select() having
		// only a default condition.
		expected := model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
			[]model_starlark.SelectGroup{model_starlark.NewSelectGroup(nil, eval.String("a"), "")},
			0,
		)

		var unpacked *model_starlark.Select[object.LocalReference, model_core.CreatedObjectTree]
		require.NoError(t, unpacker.UnpackInto(thread, eval.String("a"), &unpacked))
		require.Equal(t, expected, unpacked)

		canonicalized, err := unpacker.Canonicalize(thread, eval.String("a"))
		require.NoError(t, err)
		require.Equal(t, expected, canonicalized)
	})

	t.Run("InvalidValue", func(t *testing.T) {
		// Values should be canonicalized using the provided
		// unpacker.
		var unpacked *model_starlark.Select[object.LocalReference, model_core.CreatedObjectTree]
		require.EqualError(t, unpacker.UnpackInto(thread, eval.MakeInt(42), &unpacked), "got int, want string")
	})

	t.Run("Select", func(t *testing.T) {
		// select() objects should be rejected, even if they only
		// have a default condition.
		value := model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
			[]model_starlark.SelectGroup{model_starlark.NewSelectGroup(nil, eval.String("a"), "")},
			0,
		)

		var unpacked *model_starlark.Select[object.LocalReference, model_core.CreatedObjectTree]
		require.EqualError(t, unpacker.UnpackInto(thread, value, &unpacked), "attribute is not configurable, meaning select() cannot be used")

		_, err := unpacker.Canonicalize(thread, value)
		require.EqualError(t, err, "attribute is not configurable, meaning select() cannot be used")
	})
}

func TestSelectConditions(t *testing.T) {
	identifier := func(s string) label.ResolvedLabel {
		return util.Must(label.NewResolvedLabel(s))
	}
	callSelect := func(t *testing.T, conditions string) (eval.Value, *eval.Thread, error) {
		thread := newTestThread(t)
		thread.SetLocal(model_starlark.LabelResolverKey, NewMockLabelResolver(gomock.NewController(t)))
		globals, err := execBzlFile(thread, util.Must(label.NewCanonicalLabel("@@rules+//pkg:defs.bzl")), `
def my_select():
    return select(`+conditions+`)
`, nil)
		require.NoError(t, err)
		thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
		value, err := eval.Call(thread, globals["my_select"], eval.Args{})
		return value, thread, err
	}
	unpackSelect := func(thread *eval.Thread, currentPackage string, value eval.Value) (*model_starlark.Select[object.LocalReference, model_core.CreatedObjectTree], error) {
		var unpacked *model_starlark.Select[object.LocalReference, model_core.CreatedObjectTree]
		err := model_starlark.NewSelectUnpackerInto[object.LocalReference, model_core.CreatedObjectTree](
			util.Must(label.NewCanonicalPackage(currentPackage)),
			unpack.String,
		).UnpackInto(thread, value, &unpacked)
		return unpacked, err
	}

	t.Run("ResolvedWhenUnpacked", func(t *testing.T) {
		// Conditions should be resolved relative to the package
		// provided to the unpacker, except if they are already
		// Label objects.
		value, thread, err := callSelect(t, `{":a": "x", Label(":b"): "y", "//conditions:default": "z"}`)
		require.NoError(t, err)
		for _, currentPackage := range []string{"@@main+//foo", "@@other+//bar"} {
			unpacked, err := unpackSelect(thread, currentPackage, value)
			require.NoError(t, err)
			require.Equal(t, model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
				[]model_starlark.SelectGroup{model_starlark.NewSelectGroup(
					map[label.ResolvedLabel]eval.Value{
						identifier(currentPackage + ":a"): eval.String("x"),
						identifier("@@rules+//pkg:b"):     eval.String("y"),
					},
					eval.String("z"),
					"",
				)},
				0,
			), unpacked)
		}
	})

	t.Run("Global", func(t *testing.T) {
		// Conditions should be resolved immediately if select()
		// is called while loading a .bzl file, as the resulting
		// object may need to be encoded.
		thread := newTestThread(t)
		thread.SetLocal(model_starlark.LabelResolverKey, NewMockLabelResolver(gomock.NewController(t)))
		globals, err := execBzlFile(thread, util.Must(label.NewCanonicalLabel("@@rules+//pkg:defs.bzl")), `
X = select({":a": "x"})
`, nil)
		require.NoError(t, err)
		unpacked, err := unpackSelect(thread, "@@main+//foo", globals["X"])
		require.NoError(t, err)
		require.Equal(t, model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
			[]model_starlark.SelectGroup{model_starlark.NewSelectGroup(
				map[label.ResolvedLabel]eval.Value{
					identifier("@@rules+//pkg:a"): eval.String("x"),
				},
				nil,
				"",
			)},
			0,
		), unpacked)
	})

	t.Run("Duplicate", func(t *testing.T) {
		value, thread, err := callSelect(t, `{":a": "x", Label(":a"): "y"}`)
		require.NoError(t, err)
		_, err = unpackSelect(thread, "@@main+//foo", value)
		require.NoError(t, err)
		_, err = unpackSelect(thread, "@@rules+//pkg", value)
		require.EqualError(t, err, "got multiple conditions with identifier \"@@rules+//pkg:a\"")
	})

	t.Run("MultipleDefaults", func(t *testing.T) {
		value, thread, err := callSelect(t, `{"//conditions:default": "x", Label("//conditions:default"): "y"}`)
		require.NoError(t, err)
		_, err = unpackSelect(thread, "@@main+//foo", value)
		require.EqualError(t, err, "got multiple default conditions")
	})

	t.Run("InvalidLabel", func(t *testing.T) {
		value, thread, err := callSelect(t, `{"//foo//bar": "x"}`)
		require.NoError(t, err)
		_, err = unpackSelect(thread, "@@main+//foo", value)
		require.ErrorContains(t, err, "resolving condition")
	})

	t.Run("InvalidType", func(t *testing.T) {
		_, _, err := callSelect(t, `{123: "x"}`)
		require.ErrorContains(t, err, "select: got condition of type int, want Label or str")
	})
}
