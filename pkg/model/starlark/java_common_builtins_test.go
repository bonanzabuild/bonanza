package starlark_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord/protorecordtest"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

const javaCommonBuiltinsTestPrelude = `
java_common = _builtins.internal.java_common_internal_do_not_use
FooInfo = provider()
BarInfo = provider()
`

func TestJavaCommonBuiltinsCheckProviderInstances(t *testing.T) {
	for name, tc := range map[string]struct {
		call     string
		expected string
	}{
		"Empty":              {call: `[], "deps", FooInfo`},
		"Matching":           {call: `[FooInfo(a = 1), FooInfo()], "deps", FooInfo`},
		"OtherProvider":      {call: `[FooInfo(), BarInfo()], "deps", FooInfo`, expected: "at index 1 of deps, got element of type BarInfo, want FooInfo"},
		"Struct":             {call: `[struct()], "deps", FooInfo`, expected: "at index 0 of deps, got element of type struct, want FooInfo"},
		"NotAStruct":         {call: `["hello"], "deps", FooInfo`, expected: "at index 0 of deps, got element of type string, want FooInfo"},
		"ProviderAsInstance": {call: `[FooInfo], "deps", FooInfo`, expected: "at index 0 of deps, got element of type provider, want FooInfo"},
		"NotAProvider":       {call: `[], "deps", struct`, expected: "got builtin_function_or_method, want provider"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := execBzlFile(
				newTestThread(t),
				util.Must(label.NewCanonicalLabel("@@main+//:test.bzl")),
				javaCommonBuiltinsTestPrelude+"java_common.check_provider_instances("+tc.call+")\n",
				/* predeclared = */ nil,
			)
			if tc.expected == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.expected)
			}
		})
	}
}

func TestJavaCommonBuiltinsTargetKind(t *testing.T) {
	targetLabel := util.Must(label.NewCanonicalLabel("@@main+//:target"))
	newTarget := func(ruleKind string) eval.Value {
		return model_starlark.NewTargetReference(
			targetLabel.AsResolved(),
			model_starlark.NewConfiguredTargetReference[object.LocalReference, model_core.CreatedObjectTree](
				targetLabel,
				ruleKind,
				model_core.NewSimpleMessage[object.LocalReference](protorecordtest.NewRepeatedMessage[model_starlark_pb.StructView]()),
			),
		)
	}

	globals, err := execBzlFile(
		newTestThread(t),
		util.Must(label.NewCanonicalLabel("@@main+//:test.bzl")),
		javaCommonBuiltinsTestPrelude+`
rule_kind = java_common.target_kind(rule_target)
file_kind = java_common.target_kind(file_target)
other_kind = java_common.target_kind("not a target")
`,
		map[string]eval.Value{
			"file_target": newTarget(""),
			"rule_target": newTarget("java_library"),
		},
	)
	require.NoError(t, err)
	require.Equal(t, eval.String("java_library"), globals["rule_kind"])
	require.Equal(t, eval.String(""), globals["file_kind"])
	require.Equal(t, eval.String(""), globals["other_kind"])

	_, err = execBzlFile(
		newTestThread(t),
		util.Must(label.NewCanonicalLabel("@@main+//:test.bzl")),
		javaCommonBuiltinsTestPrelude+"java_common.target_kind(target)\n",
		map[string]eval.Value{
			"target": model_starlark.NewTargetReference[object.LocalReference, model_core.CreatedObjectTree](
				targetLabel.AsResolved(),
				/* configured = */ nil,
			),
		},
	)
	require.ErrorContains(t, err, "target is not configured")
}
