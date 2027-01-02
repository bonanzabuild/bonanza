package starlark_test

import (
	"testing"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

func TestComputeDefaultAttrValuePart(t *testing.T) {
	labelAttr := (&model_starlark_pb.AttrBuilder{}).
		SetLabel((&model_starlark_pb.Attr_LabelTypeBuilder{}).Build())
	labelListAttr := (&model_starlark_pb.AttrBuilder{}).
		SetLabelList((&model_starlark_pb.Attr_LabelListTypeBuilder{}).Build())
	labelKeyedStringDictAttr := (&model_starlark_pb.AttrBuilder{}).
		SetLabelKeyedStringDict((&model_starlark_pb.Attr_LabelKeyedStringDictTypeBuilder{}).Build())
	stringKeyedLabelDictAttr := (&model_starlark_pb.AttrBuilder{}).
		SetStringKeyedLabelDict((&model_starlark_pb.Attr_StringKeyedLabelDictTypeBuilder{}).Build())

	newLabel := func(l string) eval.Value {
		return model_starlark.NewLabel[object.LocalReference, model_core.CreatedObjectTree](util.Must(label.NewResolvedLabel(l)))
	}
	for name, tc := range map[string]struct {
		attr          *model_starlark_pb.AttrBuilder
		function      string
		expected      string
		expectedError string
	}{
		"Label":                     {attr: labelAttr, function: `lambda enabled, name: {"target": A}[name] if enabled else None`, expected: `"<@@rules+//:a>"`},
		"LabelNone":                 {attr: labelAttr, function: `lambda disabled: A if disabled else None`, expected: `None`},
		"LabelString":               {attr: labelAttr, function: `lambda: ":a"`, expectedError: "computed default value: got string, want Label"},
		"LabelList":                 {attr: labelListAttr, function: `lambda: [A, B]`, expected: `["<@@rules+//:a>", "<@@rules+//:b>"]`},
		"LabelListNone":             {attr: labelListAttr, function: `lambda: None`, expected: `[]`},
		"LabelListLabel":            {attr: labelListAttr, function: `lambda: A`, expectedError: "computed default value: got Label, want list"},
		"LabelListString":           {attr: labelListAttr, function: `lambda: [":a"]`, expectedError: "computed default value: got string, want Label"},
		"LabelKeyedStringDict":      {attr: labelKeyedStringDictAttr, function: `lambda name: {A: name}`, expected: `{"<@@rules+//:a>": "target"}`},
		"LabelKeyedStringDictValue": {attr: labelKeyedStringDictAttr, function: `lambda: {A: 1}`, expectedError: "computed default value: got int, want string"},
		"StringKeyedLabelDict":      {attr: stringKeyedLabelDictAttr, function: `lambda name: {name: A}`, expected: `{"target": "<@@rules+//:a>"}`},
		"StringKeyedLabelDictNone":  {attr: stringKeyedLabelDictAttr, function: `lambda: None`, expected: `{}`},
		"StringKeyedLabelDictList":  {attr: stringKeyedLabelDictAttr, function: `lambda: []`, expectedError: "computed default value: got list, want dict"},
		"UnknownAttr":               {attr: labelAttr, function: `lambda unknown: None`, expectedError: `computed default value depends on attr "unknown", which does not exist, has a computed default value itself, or is a label attr that uses select()`},
		"Failure":                   {attr: labelAttr, function: `lambda: fail("Oops")`, expectedError: "Oops"},
	} {
		t.Run(name, func(t *testing.T) {
			thread := newTestThread(t)
			globals, err := execBzlFile(
				thread,
				util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl")),
				"function = "+tc.function+"\n",
				map[string]eval.Value{
					"A": newLabel("@@rules+//:a"),
					"B": newLabel("@@rules+//:b"),
				},
			)
			require.NoError(t, err)

			part, err := model_starlark.ComputeDefaultAttrValuePart[object.LocalReference, model_core.CreatedObjectTree](
				thread,
				model_core.MustBuildView[model_starlark_pb.AttrView](tc.attr),
				globals["function"].(eval.Function),
				map[string]any{
					"disabled": eval.Bool(false),
					"enabled":  eval.Bool(true),
					"name":     eval.String("target"),
				},
				func(l label.ResolvedLabel) (eval.Value, error) {
					return eval.String("<" + l.String() + ">"), nil
				},
			)
			if tc.expectedError != "" {
				require.ErrorContains(t, err, tc.expectedError)
				return
			}
			require.NoError(t, err)
			value, err := part.Value(thread)
			require.NoError(t, err)
			actual, err := eval.Repr(thread, value)
			require.NoError(t, err)
			require.Equal(t, tc.expected, actual)
		})
	}
}

func TestAttrComputedDefault(t *testing.T) {
	// Like Bazel, only label attrs may have a default value that is
	// computed by a function.
	for name, permitted := range map[string]bool{
		"bool":                    false,
		"int":                     false,
		"int_list":                false,
		"label":                   true,
		"label_keyed_string_dict": true,
		"label_list":              true,
		"string":                  false,
		"string_dict":             false,
		"string_keyed_label_dict": true,
		"string_list":             false,
		"string_list_dict":        false,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := execBzlFile(
				newTestThread(t),
				util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl")),
				"ATTR = attr."+name+"(default = lambda: None)\n",
				nil,
			)
			if permitted {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "default")
			}
		})
	}
}

func TestComputedDefaultOnlyPermittedForRules(t *testing.T) {
	exec := func(call string) error {
		_, err := execBzlFile(
			newTestThread(t),
			util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl")),
			"def _impl(ctx):\n    pass\n"+
				"ATTRS = {\"_a\": attr.string(default = \"a\"), \"_b\": attr.label(default = lambda: None)}\n"+
				call,
			nil,
		)
		return err
	}

	require.NoError(t, exec("rule(implementation = _impl, attrs = ATTRS)"))
	for _, call := range []string{
		"aspect(implementation = _impl, attrs = ATTRS)",
		"macro(implementation = _impl, attrs = ATTRS | {\"c\": None})",
		"repository_rule(implementation = _impl, attrs = ATTRS)",
		"subrule(implementation = _impl, attrs = ATTRS)",
		"tag_class(attrs = ATTRS)",
	} {
		require.ErrorContains(t, exec(call), "attr \"_b\": only attributes of rules may have a computed default value")
	}
}
