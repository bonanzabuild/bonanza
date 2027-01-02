package starlark_test

import (
	"fmt"
	"math/big"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/protorecordtest"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	"bonanza.build/pkg/label"
	"bonanza.build/pkg/model/chunking"
	model_core "bonanza.build/pkg/model/core"
	model_encoding "bonanza.build/pkg/model/encoding"
	model_starlark "bonanza.build/pkg/model/starlark"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestRuleExecGroups(t *testing.T) {
	thread := newTestThread(t)
	filename := util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl"))
	globals, err := execBzlFile(thread, filename, `
def _impl(ctx):
    pass

plain = rule(implementation = _impl)
implicit_test = rule(implementation = _impl, test = True)
explicit_test = rule(implementation = _impl, test = True, exec_groups = {"test": exec_group()})
analysis_test = rule(implementation = _impl, test = True, analysis_test = True)
`, nil)
	require.NoError(t, err)

	referenceFormat := util.Must(object.NewReferenceFormat(object_pb.ReferenceFormat_SHA256_V1))
	options := &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
		Context:                  t.Context(),
		ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, model_encoding.NewChainedDeterministicBinaryEncoder(nil)),
		ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, referenceFormat)),
	}
	definition := func(name string) model_core.Message[model_starlark_pb.Rule_DefinitionView, object.LocalReference] {
		identifier := util.Must(label.NewCanonicalStarlarkIdentifier(filename.String() + "%" + name))
		rule := globals[name].(model_starlark.EncodableValue[object.LocalReference, model_core.CreatedObjectTree])
		encoded, err := encodeValueView(rule.EncodeValue(thread, &identifier, model_starlark.NewValueEncodingContext(options)))
		require.NoError(t, err)
		return model_core.Nested(encoded.Decay(), encoded.Message.GetRule().GetDefinition())
	}
	execGroups := func(name string) protorecord.RepeatedMessage[model_starlark_pb.NamedExecGroupView] {
		return definition(name).Message.GetExecGroups()
	}

	require.Equal(t, 1, execGroups("plain").Len())

	implicit := execGroups("implicit_test")
	require.Equal(t, 2, implicit.Len())
	require.Equal(t, "test", implicit.At(1).GetName())
	toolchains := implicit.At(1).GetExecGroup().GetToolchains()
	require.Equal(t, 1, toolchains.Len())
	require.Equal(t, "@@bazel_tools+//tools/test:default_test_toolchain_type", toolchains.At(0).GetToolchainType())
	require.False(t, toolchains.At(0).GetMandatory())

	explicit := execGroups("explicit_test")
	require.Equal(t, 2, explicit.Len())
	require.Equal(t, "test", explicit.At(1).GetName())
	require.True(t, explicit.At(1).GetExecGroup().GetToolchains().IsEmpty())

	// analysis_test = True, as set by skylib's analysistest.make(),
	// is accepted. It does not affect the rule.
	require.False(t, model_core.ViewsEqual(definition("plain"), definition("implicit_test")))
	require.True(t, model_core.ViewsEqual(definition("implicit_test"), definition("analysis_test")))
}

func TestEncodeRuleIncomingEdgeTransition(t *testing.T) {
	thread := newTestThread(t)
	filename := util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl"))
	globals, err := execBzlFile(thread, filename, `
def _impl(ctx):
    pass

my_rule = rule(implementation = _impl, cfg = config.none())
default_rule = rule(implementation = _impl)
`, nil)
	require.NoError(t, err)

	options := &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
		Context:                  t.Context(),
		ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](object.SHA256V1ReferenceFormat, model_encoding.NewChainedDeterministicBinaryEncoder(nil)),
		ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, object.SHA256V1ReferenceFormat)),
	}
	encodeTransition := func(name string) model_starlark_pb.TransitionView {
		identifier := util.Must(label.NewCanonicalStarlarkIdentifier(filename.String() + "%" + name))
		rule := globals[name].(model_starlark.EncodableValue[object.LocalReference, model_core.CreatedObjectTree])
		encoded, err := encodeValueView(rule.EncodeValue(thread, &identifier, model_starlark.NewValueEncodingContext(options)))
		require.NoError(t, err)
		return encoded.Message.GetRule().GetDefinition().GetCfgTransition()
	}
	require.Equal(t, model_starlark_pb.Transition_None_case, encodeTransition("my_rule").WhichKind())
	require.Equal(t, model_starlark_pb.Transition_Target_case, encodeTransition("default_rule").WhichKind())
}

func TestRuleAnalysisTestTransition(t *testing.T) {
	// Analysis tests declared by skylib's analysistest.make() may
	// apply a transition created by analysis_test_transition() to
	// the target under test.
	ctrl := gomock.NewController(t)
	labelResolver := NewMockLabelResolver(ctrl)
	labelResolver.EXPECT().GetCanonicalRepo(util.Must(label.NewCanonicalRepo("rules+")), util.Must(label.NewApparentRepo("other"))).
		Return(new(util.Must(label.NewCanonicalRepo("other+"))), nil)
	labelResolver.EXPECT().GetCanonicalRepo(util.Must(label.NewCanonicalRepo("rules+")), util.Must(label.NewApparentRepo("bazel_tools"))).
		Return(new(util.Must(label.NewCanonicalRepo("bazel_tools+"))), nil).
		AnyTimes()
	thread := newTestThread(t)
	thread.SetLocal(model_starlark.LabelResolverKey, labelResolver)
	filename := util.Must(label.NewCanonicalLabel("@@rules+//pkg:defs.bzl"))
	globals, err := execBzlFile(thread, filename, `
def _impl(ctx):
    pass

_named_transition = analysis_test_transition(
    settings = {"//pkg:flag": False},
)

my_test = rule(
    implementation = _impl,
    analysis_test = True,
    attrs = {
        "target_under_test": attr.label(
            cfg = analysis_test_transition(
                settings = {
                    "@other//:setting": 3,
                    "//command_line_option:compilation_mode": "opt",
                    ":flag": True,
                },
            ),
        ),
        "other_target_under_test": attr.label(cfg = _named_transition),
        "label_target_under_test": attr.label(
            cfg = analysis_test_transition(
                settings = {
                    Label("//command_line_option:compilation_mode"): "dbg",
                    Label("@bazel_tools//command_line_option:compilation_mode"): "opt",
                    Label(":flag"): True,
                },
            ),
        ),
        "split_target_under_test": attr.label(
            cfg = analysis_test_transition(
                settings = {
                    "y": {":flag": False},
                    "x": {":flag": True},
                },
            ),
        ),
    },
    test = True,
)
`, nil)
	require.NoError(t, err)

	options := &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
		Context:                  t.Context(),
		ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](object.SHA256V1ReferenceFormat, model_encoding.NewChainedDeterministicBinaryEncoder(nil)),
		ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, object.SHA256V1ReferenceFormat)),
	}
	identifier := util.Must(label.NewCanonicalStarlarkIdentifier(filename.String() + "%my_test"))
	rule := globals["my_test"].(model_starlark.EncodableValue[object.LocalReference, model_core.CreatedObjectTree])
	encoded, err := encodeValueView(rule.EncodeValue(thread, &identifier, model_starlark.NewValueEncodingContext(options)))
	require.NoError(t, err)
	cfgs := map[string]model_starlark_pb.TransitionView{}
	for namedAttr := range encoded.Message.GetRule().GetDefinition().GetAttrs().Values() {
		cfgs[namedAttr.GetName()] = namedAttr.GetAttr().GetLabel().GetValueOptions().GetCfg()
	}

	t.Run("Inline", func(t *testing.T) {
		// The transition sets build settings to fixed values,
		// keyed by resolved label. It yields a single
		// configuration.
		cfg := cfgs["target_under_test"]
		require.Equal(t, model_starlark_pb.Transition_UserDefined_case, cfg.WhichKind())
		definition := cfg.GetUserDefined().GetDefinition()
		require.Equal(t, model_starlark_pb.Transition_UserDefined_Definition_Static_case, definition.WhichType())
		static := definition.GetStatic()
		require.Equal(t, "@@rules+//pkg", definition.GetCanonicalPackage())
		require.Equal(t, 1, static.GetOutputConfigurations().Len())
		outputConfiguration := static.GetOutputConfigurations().At(0)
		require.Equal(t, "", outputConfiguration.GetKey())
		outputs := outputConfiguration.GetOutputs()
		require.Equal(t, 3, outputs.Len())
		require.Equal(t, "@@bazel_tools+//command_line_option:compilation_mode", outputs.At(0).GetBuildSettingLabel())
		require.Equal(t, "opt", string(outputs.At(0).GetValue().GetStr().GetContentsInline()))
		require.Equal(t, "@@other+//:setting", outputs.At(1).GetBuildSettingLabel())
		require.Equal(t, model_starlark_pb.Value_Int_case, outputs.At(1).GetValue().WhichKind())
		require.Equal(t, int64(3), model_starlark.DecodeInt(outputs.At(1).GetValue().GetInt()).Int64())
		require.Equal(t, "@@rules+//pkg:flag", outputs.At(2).GetBuildSettingLabel())
		require.True(t, outputs.At(2).GetValue().GetBool())
	})

	t.Run("Named", func(t *testing.T) {
		// Transitions assigned to globals are referenced by
		// identifier, instead of being inlined.
		cfg := cfgs["other_target_under_test"]
		require.Equal(t, model_starlark_pb.Transition_UserDefined_case, cfg.WhichKind())
		require.Equal(t, "@@rules+//pkg:defs.bzl%_named_transition", cfg.GetUserDefined().GetIdentifier())
	})

	t.Run("LabelKeys", func(t *testing.T) {
		// Only strings starting with "//command_line_option:"
		// refer to native command line options. Label objects
		// always refer to a target in a specific repo.
		cfg := cfgs["label_target_under_test"]
		require.Equal(t, model_starlark_pb.Transition_UserDefined_case, cfg.WhichKind())
		outputConfigurations := cfg.GetUserDefined().GetDefinition().GetStatic().GetOutputConfigurations()
		require.Equal(t, 1, outputConfigurations.Len())
		outputs := outputConfigurations.At(0).GetOutputs()
		require.Equal(t, 3, outputs.Len())
		require.Equal(t, "@@bazel_tools+//command_line_option:compilation_mode", outputs.At(0).GetBuildSettingLabel())
		require.Equal(t, "opt", string(outputs.At(0).GetValue().GetStr().GetContentsInline()))
		require.Equal(t, "@@rules+//command_line_option:compilation_mode", outputs.At(1).GetBuildSettingLabel())
		require.Equal(t, "dbg", string(outputs.At(1).GetValue().GetStr().GetContentsInline()))
		require.Equal(t, "@@rules+//pkg:flag", outputs.At(2).GetBuildSettingLabel())
		require.True(t, outputs.At(2).GetValue().GetBool())
	})

	t.Run("DictOfDicts", func(t *testing.T) {
		// Unlike Bazel, settings may describe multiple
		// configurations, in the same way as the return value
		// of a transition's implementation function.
		cfg := cfgs["split_target_under_test"]
		require.Equal(t, model_starlark_pb.Transition_UserDefined_case, cfg.WhichKind())
		outputConfigurations := cfg.GetUserDefined().GetDefinition().GetStatic().GetOutputConfigurations()
		require.Equal(t, 2, outputConfigurations.Len())
		for i, expected := range []struct {
			key   string
			value bool
		}{{"x", true}, {"y", false}} {
			outputConfiguration := outputConfigurations.At(i)
			require.Equal(t, expected.key, outputConfiguration.GetKey())
			require.Equal(t, 1, outputConfiguration.GetOutputs().Len())
			require.Equal(t, "@@rules+//pkg:flag", outputConfiguration.GetOutputs().At(0).GetBuildSettingLabel())
			require.Equal(t, expected.value, outputConfiguration.GetOutputs().At(0).GetValue().GetBool())
		}
	})

	t.Run("DuplicateLabel", func(t *testing.T) {
		_, err := execBzlFile(thread, filename, `
analysis_test_transition(
    settings = {":flag": True, "//pkg:flag": False},
)
`, nil)
		require.ErrorContains(t, err, "dict contains duplicate keys")

		_, err = execBzlFile(thread, filename, `
analysis_test_transition(
    settings = {
        "//command_line_option:compilation_mode": "opt",
        Label("@bazel_tools//command_line_option:compilation_mode"): "dbg",
    },
)
`, nil)
		require.ErrorContains(t, err, "dict contains duplicate keys")
	})

	t.Run("InvalidLabel", func(t *testing.T) {
		_, err := execBzlFile(thread, filename, `
analysis_test_transition(
    settings = {"//pkg:": True},
)
`, nil)
		require.ErrorContains(t, err, "build setting label \"//pkg:\"")

		_, err = execBzlFile(thread, filename, `
analysis_test_transition(
    settings = {"//command_line_option:": True},
)
`, nil)
		require.ErrorContains(t, err, "invalid build setting label \"//command_line_option:\"")
	})
}

func TestRuleCallTest(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	referenceFormat := util.Must(object.NewReferenceFormat(object_pb.ReferenceFormat_SHA256_V1))
	encoder := model_encoding.NewChainedDeterministicBinaryEncoder(nil)

	// callRule invokes a rule from within a BUILD file, returning
	// the rule target that is registered.
	callRule := func(t *testing.T, ruleType model_starlark_pb.Rule_Definition_Type, kwargs ...eval.NamedArg) (model_starlark_pb.RuleTargetView, error) {
		objectManager := NewMockObjectManagerForTesting(ctrl)
		targetRegistrar := model_starlark.NewTargetRegistrar[object.LocalReference, model_core.CreatedObjectTree](
			ctx,
			model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
			util.Must(chunking.NewParameters(16*1024, 8*(16*1024), referenceFormat)),
			objectManager,
			&model_starlark.ValueReaders[object.LocalReference]{},
			model_core.NewSimpleMessage[object.LocalReference](model_starlark_pb.InheritableAttrsView{}),
		)
		defer targetRegistrar.Discard()

		thread := newTestThread(t)
		thread.SetLocal(model_starlark.TargetRegistrarKey, targetRegistrar)
		thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
		thread.SetLocal(model_starlark.ValueEncodingOptionsKey, &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
			Context:                  ctx,
			ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
			ObjectManager:            objectManager,
			ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, referenceFormat)),
		})

		identifier := util.Must(label.NewCanonicalStarlarkIdentifier("@@rules+//:defs.bzl%my_rule"))
		rule := model_starlark.NewRule(
			&identifier,
			model_starlark.NewStarlarkRuleDefinition[object.LocalReference, model_core.CreatedObjectTree](
				/* attrs = */ nil,
				/* buildSetting = */ nil,
				/* cfg = */ nil,
				/* execGroups = */ nil,
				/* implementation = */ nil,
				/* initializer = */ nil,
				/* provides = */ nil,
				ruleType,
				/* subrules = */ nil,
			),
		)
		if _, err := eval.Call(thread, rule, eval.Args{Named: append([]eval.NamedArg{{Name: "name", Value: eval.String("t")}}, kwargs...)}); err != nil {
			return model_starlark_pb.RuleTargetView{}, err
		}
		return getTargetDefinition(t, targetRegistrar, "t").GetRuleTarget(), nil
	}
	intValue := func(i int64) *model_starlark_pb.ValueBuilder {
		return (&model_starlark_pb.ValueBuilder{}).
			SetInt(model_starlark.EncodeInt(big.NewInt(i)))
	}
	noMatchGroup := func(v *model_starlark_pb.ValueBuilder) *model_starlark_pb.Select_GroupBuilder {
		return (&model_starlark_pb.Select_GroupBuilder{}).
			SetNoMatchValue(v.Build())
	}

	t.Run("NotATest", func(t *testing.T) {
		// Attributes specific to tests should not be accepted
		// by other rules.
		ruleTarget, err := callRule(t, model_starlark_pb.Rule_Definition_NON_EXECUTABLE)
		require.NoError(t, err)
		require.False(t, ruleTarget.GetTest().IsSet())

		_, err = callRule(t, model_starlark_pb.Rule_Definition_NON_EXECUTABLE, eval.NamedArg{Name: "size", Value: eval.String("small")})
		require.ErrorContains(t, err, "unexpected keyword argument 'size'")
	})

	t.Run("Defaults", func(t *testing.T) {
		ruleTarget, err := callRule(t, model_starlark_pb.Rule_Definition_TEST)
		require.NoError(t, err)
		protorecordtest.RequireEqual(t, (&model_starlark_pb.RuleTarget_TestBuilder{}).
			SetSize(model_starlark_pb.TestSize_MEDIUM).
			SetTimeout(model_starlark_pb.TestTimeout_MODERATE).
			SetShardCount(protorecord.BuildRepeatedMessage(noMatchGroup(intValue(1)).Build())).
			SetArgs(protorecord.BuildRepeatedMessage(noMatchGroup((&model_starlark_pb.ValueBuilder{}).
				SetList((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).Build())).Build())), ruleTarget.GetTest())
	})

	t.Run("TimeoutDerivedFromSize", func(t *testing.T) {
		ruleTarget, err := callRule(t, model_starlark_pb.Rule_Definition_TEST, eval.NamedArg{Name: "size", Value: eval.String("enormous")})
		require.NoError(t, err)
		require.Equal(t, model_starlark_pb.TestSize_ENORMOUS, ruleTarget.GetTest().GetSize())
		require.Equal(t, model_starlark_pb.TestTimeout_ETERNAL, ruleTarget.GetTest().GetTimeout())
	})

	t.Run("Explicit", func(t *testing.T) {
		// shard_count and args are configurable.
		condition := util.Must(label.NewResolvedLabel("@@main+//:cond"))
		ruleTarget, err := callRule(
			t,
			model_starlark_pb.Rule_Definition_TEST,
			eval.NamedArg{Name: "size", Value: eval.String("small")},
			eval.NamedArg{Name: "timeout", Value: eval.String("long")},
			eval.NamedArg{Name: "flaky", Value: eval.True},
			eval.NamedArg{Name: "local", Value: eval.True},
			eval.NamedArg{Name: "shard_count", Value: model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
				[]model_starlark.SelectGroup{
					model_starlark.NewSelectGroup(
						map[label.ResolvedLabel]eval.Value{condition: eval.MakeInt(4)},
						eval.MakeInt(2),
						"",
					),
				},
				/* concatenationOperator = */ 0,
			)},
			eval.NamedArg{Name: "args", Value: eval.NewList([]eval.Value{eval.String("--foo")})},
		)
		require.NoError(t, err)
		protorecordtest.RequireEqual(t, (&model_starlark_pb.RuleTarget_TestBuilder{}).
			SetSize(model_starlark_pb.TestSize_SMALL).
			SetTimeout(model_starlark_pb.TestTimeout_LONG).
			SetFlaky(true).
			SetLocal(true).
			SetShardCount(protorecord.BuildRepeatedMessage((&model_starlark_pb.Select_GroupBuilder{}).
				SetConditions(protorecord.BuildRepeatedMessage((&model_starlark_pb.Select_ConditionBuilder{}).
					SetConditionIdentifier("@@main+//:cond").
					SetValue(intValue(4).Build()).Build())).
				SetNoMatchValue(intValue(2).Build()).Build())).
			SetArgs(protorecord.BuildRepeatedMessage(noMatchGroup((&model_starlark_pb.ValueBuilder{}).
				SetList((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
					SetElements(protorecord.BuildRepeatedMessage((&model_starlark_pb.ValueListBuilder{}).
						SetLeaf(newStringValue("--foo").Build()).Build())).Build())).Build())), ruleTarget.GetTest())
	})

	t.Run("InvalidValues", func(t *testing.T) {
		for name, testCase := range map[string]struct {
			kwarg         eval.NamedArg
			expectedError string
		}{
			"Size":     {eval.NamedArg{Name: "size", Value: eval.String("huge")}, "attribute \"size\": invalid test size \"huge\""},
			"SizeCase": {eval.NamedArg{Name: "size", Value: eval.String("SMALL")}, "attribute \"size\": invalid test size \"SMALL\""},
			"Timeout":  {eval.NamedArg{Name: "timeout", Value: eval.String("forever")}, "attribute \"timeout\": invalid test timeout \"forever\""},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := callRule(t, model_starlark_pb.Rule_Definition_TEST, testCase.kwarg)
				require.ErrorContains(t, err, testCase.expectedError)
			})
		}
	})
}

func TestRuleCallOutputAttr(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	referenceFormat := util.Must(object.NewReferenceFormat(object_pb.ReferenceFormat_SHA256_V1))
	encoder := model_encoding.NewChainedDeterministicBinaryEncoder(nil)
	valueEncodingOptions := &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
		Context:                  ctx,
		ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
		ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, referenceFormat)),
	}
	attr := model_starlark.NewAttr[object.LocalReference, model_core.CreatedObjectTree](
		model_starlark.NewOutputAttrType[object.LocalReference, model_core.CreatedObjectTree](""),
		/* defaultValue = */ nil,
		/* configurable = */ false,
	)

	// Outputs are never configurable, meaning they cannot be
	// provided using select().
	callRule := func(out eval.Value) error {
		objectManager := NewMockObjectManagerForTesting(ctrl)
		targetRegistrar := model_starlark.NewTargetRegistrar[object.LocalReference, model_core.CreatedObjectTree](
			ctx,
			model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
			util.Must(chunking.NewParameters(16*1024, 8*(16*1024), referenceFormat)),
			objectManager,
			&model_starlark.ValueReaders[object.LocalReference]{},
			model_core.NewSimpleMessage[object.LocalReference](model_starlark_pb.InheritableAttrsView{}),
		)
		defer targetRegistrar.Discard()

		thread := newTestThread(t)
		thread.SetLocal(model_starlark.TargetRegistrarKey, targetRegistrar)
		thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
		thread.SetLocal(model_starlark.ValueEncodingOptionsKey, valueEncodingOptions)

		identifier := util.Must(label.NewCanonicalStarlarkIdentifier("@@rules+//:defs.bzl%my_rule"))
		rule := model_starlark.NewRule(
			&identifier,
			model_starlark.NewStarlarkRuleDefinition[object.LocalReference, model_core.CreatedObjectTree](
				/* attrs = */ map[label.StarlarkIdentifier]*model_starlark.Attr[object.LocalReference, model_core.CreatedObjectTree]{
					util.Must(label.NewStarlarkIdentifier("out")): attr,
				},
				/* buildSetting = */ nil,
				/* cfg = */ nil,
				/* execGroups = */ nil,
				/* implementation = */ nil,
				/* initializer = */ nil,
				/* provides = */ nil,
				model_starlark_pb.Rule_Definition_NON_EXECUTABLE,
				/* subrules = */ nil,
			),
		)
		_, err := eval.Call(thread, rule, eval.Args{Named: []eval.NamedArg{
			{Name: "name", Value: eval.String("t")},
			{Name: "out", Value: out},
		}})
		return err
	}

	outLabel := model_starlark.NewLabel[object.LocalReference, model_core.CreatedObjectTree](util.Must(label.NewResolvedLabel("@@main+//foo:a.txt")))
	require.NoError(t, callRule(outLabel))
	require.EqualError(t, callRule(model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
		[]model_starlark.SelectGroup{model_starlark.NewSelectGroup(nil, outLabel, "")},
		0,
	)), "invalid argument \"out\": attribute is not configurable, meaning select() cannot be used")
}

func TestRuleCallBuildSetting(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	referenceFormat := util.Must(object.NewReferenceFormat(object_pb.ReferenceFormat_SHA256_V1))
	encoder := model_encoding.NewChainedDeterministicBinaryEncoder(nil)

	// callRule invokes a bool build setting rule having the
	// provided attrs from within a BUILD file, returning the build
	// setting properties of the rule target that is registered.
	callRule := func(t *testing.T, attrs map[label.StarlarkIdentifier]*model_starlark.Attr[object.LocalReference, model_core.CreatedObjectTree], kwargs ...eval.NamedArg) (model_starlark_pb.RuleTarget_BuildSettingView, error) {
		objectManager := NewMockObjectManagerForTesting(ctrl)
		targetRegistrar := model_starlark.NewTargetRegistrar[object.LocalReference, model_core.CreatedObjectTree](
			ctx,
			model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
			util.Must(chunking.NewParameters(16*1024, 8*(16*1024), referenceFormat)),
			objectManager,
			&model_starlark.ValueReaders[object.LocalReference]{},
			model_core.NewSimpleMessage[object.LocalReference](model_starlark_pb.InheritableAttrsView{}),
		)
		defer targetRegistrar.Discard()

		thread := newTestThread(t)
		thread.SetLocal(model_starlark.TargetRegistrarKey, targetRegistrar)
		thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
		thread.SetLocal(model_starlark.LabelResolverKey, NewMockLabelResolver(ctrl))
		thread.SetLocal(model_starlark.ValueEncodingOptionsKey, &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
			Context:                  ctx,
			ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
			ObjectManager:            objectManager,
			ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, referenceFormat)),
		})

		identifier := util.Must(label.NewCanonicalStarlarkIdentifier("@@rules+//:defs.bzl%my_flag"))
		rule := model_starlark.NewRule(
			&identifier,
			model_starlark.NewStarlarkRuleDefinition[object.LocalReference, model_core.CreatedObjectTree](
				attrs,
				model_starlark.NewBuildSetting(model_starlark.NewBoolBuildSettingType[object.LocalReference, model_core.CreatedObjectTree](), true),
				/* cfg = */ nil,
				/* execGroups = */ nil,
				/* implementation = */ nil,
				/* initializer = */ nil,
				/* provides = */ nil,
				model_starlark_pb.Rule_Definition_NON_EXECUTABLE,
				/* subrules = */ nil,
			),
		)
		if _, err := eval.Call(thread, rule, eval.Args{Named: append(
			[]eval.NamedArg{
				{Name: "name", Value: eval.String("t")},
				{Name: "build_setting_default", Value: eval.True},
			},
			kwargs...,
		)}); err != nil {
			return model_starlark_pb.RuleTarget_BuildSettingView{}, err
		}
		return getTargetDefinition(t, targetRegistrar, "t").GetRuleTarget().GetBuildSetting(), nil
	}
	targetScope := (&model_starlark_pb.BuildSettingScopeBuilder{}).
		SetTarget((&wellknown.EmptyBuilder{}).Build())

	t.Run("Defaults", func(t *testing.T) {
		buildSetting, err := callRule(t, nil)
		require.NoError(t, err)
		protorecordtest.RequireEqual(t, targetScope, buildSetting.GetScope())
		require.False(t, buildSetting.GetOnLeaveScope().IsSet())
	})

	t.Run("Explicit", func(t *testing.T) {
		buildSetting, err := callRule(
			t,
			nil,
			eval.NamedArg{Name: "scope", Value: eval.String("exec:--:host_flag")},
			eval.NamedArg{Name: "on_leave_scope", Value: eval.False},
		)
		require.NoError(t, err)
		protorecordtest.RequireEqual(t, (&model_starlark_pb.BuildSettingScopeBuilder{}).
			SetExec("@@main+//foo:host_flag"), buildSetting.GetScope())
		protorecordtest.RequireEqual(t, (&model_starlark_pb.ValueBuilder{}).
			SetBool(false), buildSetting.GetOnLeaveScope())
	})

	t.Run("InvalidScope", func(t *testing.T) {
		_, err := callRule(t, nil, eval.NamedArg{Name: "scope", Value: eval.String("everywhere")})
		require.ErrorContains(t, err, "invalid build setting scope \"everywhere\"")
	})

	t.Run("InvalidOnLeaveScope", func(t *testing.T) {
		// on_leave_scope must match the type of the build
		// setting.
		_, err := callRule(t, nil, eval.NamedArg{Name: "on_leave_scope", Value: eval.String("false")})
		require.Error(t, err)
	})

	t.Run("SelectScope", func(t *testing.T) {
		// The scope needs to be known prior to configuration,
		// so it cannot be configurable.
		_, err := callRule(t, nil, eval.NamedArg{Name: "scope", Value: model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
			[]model_starlark.SelectGroup{
				model_starlark.NewSelectGroup(nil, eval.String("universal"), ""),
			},
			/* concatenationOperator = */ 0,
		)})
		require.Error(t, err)
	})
}

func TestRuleCallInitializerNoneAttrs(t *testing.T) {
	// Attrs whose value is None should not be provided to the
	// initializer, so that it treats them as being absent.
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	referenceFormat := util.Must(object.NewReferenceFormat(object_pb.ReferenceFormat_SHA256_V1))
	encoder := model_encoding.NewChainedDeterministicBinaryEncoder(nil)
	targetRegistrar := model_starlark.NewTargetRegistrar[object.LocalReference, model_core.CreatedObjectTree](
		ctx,
		model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
		util.Must(chunking.NewParameters(16*1024, 8*(16*1024), referenceFormat)),
		NewMockObjectManagerForTesting(ctrl),
		&model_starlark.ValueReaders[object.LocalReference]{},
		model_core.NewSimpleMessage[object.LocalReference](model_starlark_pb.InheritableAttrsView{}),
	)
	defer targetRegistrar.Discard()

	thread := newTestThread(t)
	thread.SetLocal(model_starlark.LabelResolverKey, NewMockLabelResolver(ctrl))
	globals, err := execBzlFile(
		thread,
		util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl")),
		`
def _impl(ctx):
    pass

def _initializer(**kwargs):
    if sorted(kwargs) != ["b", "name"]:
        fail("got ", kwargs)
    return kwargs

my_rule = rule(
    implementation = _impl,
    initializer = _initializer,
    attrs = {
        "a": attr.string(),
        "b": attr.string(),
        "c": attr.string(),
    },
)
`,
		nil,
	)
	require.NoError(t, err)

	thread.SetLocal(model_starlark.TargetRegistrarKey, targetRegistrar)
	thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
	thread.SetLocal(model_starlark.ValueEncodingOptionsKey, &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{})
	_, err = eval.Call(thread, globals["my_rule"], eval.Args{Named: []eval.NamedArg{
		{Name: "name", Value: eval.String("t")},
		{Name: "a", Value: eval.None},
		{Name: "b", Value: eval.String("hello")},
	}})
	require.NoError(t, err)
}

func TestRuleCallInitializerPrivateAttrs(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	referenceFormat := util.Must(object.NewReferenceFormat(object_pb.ReferenceFormat_SHA256_V1))
	encoder := model_encoding.NewChainedDeterministicBinaryEncoder(nil)

	// callRule declares a rule in a given repo that has an
	// initializer returning an expression, and invokes it from
	// within a BUILD file.
	callRule := func(t *testing.T, repo, initializerResult string) (model_starlark_pb.RuleTargetView, error) {
		objectManager := NewMockObjectManagerForTesting(ctrl)
		targetRegistrar := model_starlark.NewTargetRegistrar[object.LocalReference, model_core.CreatedObjectTree](
			ctx,
			model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
			util.Must(chunking.NewParameters(16*1024, 8*(16*1024), referenceFormat)),
			objectManager,
			&model_starlark.ValueReaders[object.LocalReference]{},
			model_core.NewSimpleMessage[object.LocalReference](model_starlark_pb.InheritableAttrsView{}),
		)
		defer targetRegistrar.Discard()

		thread := newTestThread(t)
		thread.SetLocal(model_starlark.LabelResolverKey, NewMockLabelResolver(ctrl))
		globals, err := execBzlFile(
			thread,
			util.Must(label.NewCanonicalLabel("@@"+repo+"//:defs.bzl")),
			`
def _impl(ctx):
    pass

def _initializer(**kwargs):
    return `+initializerResult+`

my_rule = rule(
    implementation = _impl,
    initializer = _initializer,
    attrs = {
        "deps": attr.label_list(),
        "_a": attr.bool(default = False),
        "_b": attr.label_list(),
        "_c": attr.bool(default = False),
    },
)
`,
			nil,
		)
		require.NoError(t, err)

		thread.SetLocal(model_starlark.TargetRegistrarKey, targetRegistrar)
		thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
		thread.SetLocal(model_starlark.ValueEncodingOptionsKey, &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
			Context:                  ctx,
			ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
			ObjectManager:            objectManager,
			ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, referenceFormat)),
		})
		if _, err := eval.Call(thread, globals["my_rule"], eval.Args{Named: []eval.NamedArg{
			{Name: "name", Value: eval.String("t")},
			{Name: "deps", Value: eval.NewList([]eval.Value{eval.String(":dep")})},
		}}); err != nil {
			return model_starlark_pb.RuleTargetView{}, err
		}
		return getTargetDefinition(t, targetRegistrar, "t").GetRuleTarget(), nil
	}
	noMatchGroup := func(v *model_starlark_pb.ValueBuilder) *model_starlark_pb.Select_GroupBuilder {
		return (&model_starlark_pb.Select_GroupBuilder{}).
			SetNoMatchValue(v.Build())
	}

	t.Run("Allowed", func(t *testing.T) {
		// Values should be stored in the same order as the
		// attrs of the rule. Attrs that are left at their
		// default value, such as "_a" and the ones that are
		// added to rules implicitly, should be set to None.
		for _, repo := range []string{"builtins_bzl+", "builtins_core+", "rules_cc+", "rules_cc+0.2.22"} {
			ruleTarget, err := callRule(t, repo, `kwargs | {"_c": True, "_b": kwargs["deps"], "_a": None}`)
			require.NoError(t, err, repo)
			noneValue := (&model_starlark_pb.RuleTarget_AttrValueBuilder{}).
				SetValueParts(protorecord.BuildRepeatedMessage(noMatchGroup((&model_starlark_pb.ValueBuilder{}).
					SetNone((&wellknown.EmptyBuilder{}).Build())).Build()))
			depsValue := (&model_starlark_pb.RuleTarget_AttrValueBuilder{}).
				SetValueParts(protorecord.BuildRepeatedMessage(noMatchGroup((&model_starlark_pb.ValueBuilder{}).
					SetList((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
						SetElements(protorecord.BuildRepeatedMessage((&model_starlark_pb.ValueListBuilder{}).
							SetLeaf((&model_starlark_pb.ValueBuilder{}).SetLabel("@@main+//foo:dep").Build()).Build())).Build())).Build()))
			trueValue := (&model_starlark_pb.RuleTarget_AttrValueBuilder{}).
				SetValueParts(protorecord.BuildRepeatedMessage(noMatchGroup((&model_starlark_pb.ValueBuilder{}).
					SetBool(true)).Build()))

			// "__configuration", "__default_toolchains",
			// "__target_platform", "__workspace_status", "_a",
			// "_b", "_c", "deps", "features" and "toolchains".
			expected := []*model_starlark_pb.RuleTarget_AttrValueBuilder{
				noneValue, noneValue, noneValue, noneValue, noneValue,
				depsValue, trueValue, depsValue, noneValue, noneValue,
			}
			attrValues := ruleTarget.GetAttrValues()
			require.Equal(t, len(expected), attrValues.Len())
			for i, attrValue := range attrValues.All() {
				protorecordtest.RequireEqual(t, expected[i], attrValue, i)
			}
		}
	})

	t.Run("Labels", func(t *testing.T) {
		// Like for public attrs, strings should be resolved
		// relative to the package of the .bzl file.
		ruleTarget, err := callRule(t, "rules_cc+", `{"_b": kwargs["deps"] + [":extra"]}`)
		require.NoError(t, err)
		// "_b" is preceded by "__configuration",
		// "__default_toolchains", "__target_platform",
		// "__workspace_status" and "_a".
		protorecordtest.RequireEqual(t, (&model_starlark_pb.RuleTarget_AttrValueBuilder{}).
			SetValueParts(protorecord.BuildRepeatedMessage(noMatchGroup((&model_starlark_pb.ValueBuilder{}).
				SetList((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
					SetElements(protorecord.BuildRepeatedMessage(
						(&model_starlark_pb.ValueListBuilder{}).
							SetLeaf((&model_starlark_pb.ValueBuilder{}).SetLabel("@@main+//foo:dep").Build()).Build(),
						(&model_starlark_pb.ValueListBuilder{}).
							SetLeaf((&model_starlark_pb.ValueBuilder{}).SetLabel("@@rules_cc+//:extra").Build()).Build(),
					)).Build())).Build())),
			ruleTarget.GetAttrValues().At(5))
	})

	t.Run("NotAllowed", func(t *testing.T) {
		// The check should also be performed if the attr does
		// not exist, or if its value is None.
		for _, repo := range []string{"rules+", "my_rules_cc+"} {
			for _, attr := range []string{`"_a": True`, `"_a": None`, `"_nonexistent": True`} {
				_, err := callRule(t, repo, "kwargs | {"+attr+"}")
				require.ErrorContains(t, err, "file \"@@"+repo+"//:defs.bzl\" cannot use private API")
			}
		}
	})

	t.Run("NonexistentAttr", func(t *testing.T) {
		_, err := callRule(t, "rules_cc+", `kwargs | {"_nonexistent": True}`)
		require.EqualError(t, err, "initializer returned value for attr \"_nonexistent\", which does not exist")
	})

	t.Run("InvalidValue", func(t *testing.T) {
		_, err := callRule(t, "rules_cc+", `kwargs | {"_b": 123}`)
		require.ErrorContains(t, err, "invalid argument \"_b\"")
	})
}

func TestRuleCallDiscardsEncodedAttrsOnError(t *testing.T) {
	// If an attribute of a rule target cannot be encoded (e.g.,
	// because resolving a label requires a value that has not been
	// computed yet, causing evaluation to be restarted), the
	// values of the attributes encoded before it must be released.
	// Otherwise the leak checker turns the restart into a failure.
	type metadata = *model_core.LeakCheckingReferenceMetadata[model_core.NoopReferenceMetadata]
	ctx := t.Context()
	encoder := model_encoding.NewChainedDeterministicBinaryEncoder(nil)
	chunkingParameters := util.Must(chunking.NewParameters(1024, 8*1024, object.SHA256V1ReferenceFormat))
	objectManager := model_core.NewLeakCheckingObjectManager[object.LocalReference, model_core.NoopReferenceMetadata](discardingObjectManager{}, true)
	targetRegistrar := model_starlark.NewTargetRegistrar[object.LocalReference, metadata](
		ctx,
		model_starlark.NewValueCreators[metadata](chunkingParameters.GetReferenceFormat(), encoder),
		chunkingParameters,
		objectManager,
		&model_starlark.ValueReaders[object.LocalReference]{},
		model_core.NewSimpleMessage[object.LocalReference](model_starlark_pb.InheritableAttrsView{}),
	)
	defer targetRegistrar.Discard()

	thread := newTestThread(t)
	thread.SetLocal(model_starlark.TargetRegistrarKey, targetRegistrar)
	thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
	thread.SetLocal(model_starlark.ValueEncodingOptionsKey, &model_starlark.ValueEncodingOptions[object.LocalReference, metadata]{
		Context:                  ctx,
		ObjectCreators:           model_starlark.NewValueCreators[metadata](chunkingParameters.GetReferenceFormat(), encoder),
		ObjectManager:            objectManager,
		ObjectChunkingParameters: chunkingParameters,
	})

	identifier := util.Must(label.NewCanonicalStarlarkIdentifier("@@rules+//:defs.bzl%my_rule"))
	rule := model_starlark.NewRule(
		&identifier,
		model_starlark.NewStarlarkRuleDefinition[object.LocalReference, metadata](
			/* attrs = */ map[label.StarlarkIdentifier]*model_starlark.Attr[object.LocalReference, metadata]{
				util.Must(label.NewStarlarkIdentifier("a")): model_starlark.NewAttr[object.LocalReference, metadata](
					model_starlark.NewStringListAttrType[object.LocalReference, metadata](true),
					/* defaultValue = */ nil,
					/* configurable = */ true,
				),
				util.Must(label.NewStarlarkIdentifier("b")): model_starlark.NewAttr[object.LocalReference, metadata](
					model_starlark.NewIntAttrType[object.LocalReference, metadata](nil),
					/* defaultValue = */ nil,
					/* configurable = */ true,
				),
			},
			/* buildSetting = */ nil,
			/* cfg = */ nil,
			/* execGroups = */ nil,
			/* implementation = */ nil,
			/* initializer = */ nil,
			/* provides = */ nil,
			model_starlark_pb.Rule_Definition_NON_EXECUTABLE,
			/* subrules = */ nil,
		),
	)

	// Attributes are encoded in alphabetical order. Make "a" large
	// enough that encoding it creates objects, and let "b" fail.
	strs := make([]eval.Value, 0, 1000)
	for i := range cap(strs) {
		strs = append(strs, eval.String(fmt.Sprintf("element %d", i)))
	}
	_, err := eval.Call(thread, rule, eval.Args{Named: []eval.NamedArg{
		{Name: "name", Value: eval.String("t")},
		{Name: "a", Value: eval.NewList(strs)},
		{Name: "b", Value: eval.String("not an int")},
	}})
	require.ErrorContains(t, err, "invalid argument \"b\"")
	require.Equal(t, 0, objectManager.GetCurrentValidMetadataCount())
}

func TestRuleNeedsWorkspaceStatus(t *testing.T) {
	// Rules should only depend on the workspace status if they have
	// no explicit "needs", or if it contains "workspace_status".
	valueEncodingOptions := &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
		Context:                  t.Context(),
		ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](object.SHA256V1ReferenceFormat, model_encoding.NewChainedDeterministicBinaryEncoder(nil)),
		ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, object.SHA256V1ReferenceFormat)),
	}
	for args, expected := range map[string]bool{
		"":                                 true,
		"needs = [], ":                     false,
		"needs = [\"workspace_status\"], ": true,
	} {
		thread := newTestThread(t)
		thread.SetLocal(model_starlark.LabelResolverKey, NewMockLabelResolver(gomock.NewController(t)))
		globals, err := execBzlFile(
			thread,
			util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl")),
			"def _impl(ctx):\n    pass\nRULE = rule("+args+"implementation = _impl)\n",
			nil,
		)
		require.NoError(t, err)
		identifier := util.Must(label.NewCanonicalStarlarkIdentifier("@@rules+//:defs.bzl%RULE"))
		encodedRule, err := encodeValueView(globals["RULE"].(model_starlark.EncodableValue[object.LocalReference, model_core.CreatedObjectTree]).EncodeValue(newTestThread(t), &identifier, model_starlark.NewValueEncodingContext(valueEncodingOptions)))
		require.NoError(t, err)

		found := false
		for namedAttr := range encodedRule.Message.GetRule().GetDefinition().GetAttrs().Values() {
			if namedAttr.GetName() == "__workspace_status" {
				found = true
			}
		}
		require.Equal(t, expected, found, args)
	}
}

// callRuleWithInitializer executes a .bzl file named
// @@rules+//:defs.bzl that declares a rule named "my_rule". It
// subsequently calls this rule from within package @@main+//foo to
// declare a target named "t", returning the resulting rule target.
//
// Apparent repos @from_main, @from_rules and @from_macros can only be
// used from within the repo after which they are named. The .bzl file
// may declare the rule by calling make_rule(), which is a function in
// @@macros+//lib:make_rule.bzl that calls rule().
func callRuleWithInitializer(t *testing.T, bzlFile string, kwargs ...eval.NamedArg) (model_starlark_pb.RuleTargetView, error) {
	t.Helper()
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	labelResolver := NewMockLabelResolver(ctrl)
	for _, name := range []string{"main", "rules", "macros"} {
		labelResolver.EXPECT().GetCanonicalRepo(util.Must(label.NewCanonicalRepo(name+"+")), util.Must(label.NewApparentRepo("from_"+name))).
			Return(new(util.Must(label.NewCanonicalRepo("dep_of_"+name+"+"))), nil).
			AnyTimes()
	}
	referenceFormat := util.Must(object.NewReferenceFormat(object_pb.ReferenceFormat_SHA256_V1))
	encoder := model_encoding.NewChainedDeterministicBinaryEncoder(nil)
	objectManager := NewMockObjectManagerForTesting(ctrl)
	targetRegistrar := model_starlark.NewTargetRegistrar[object.LocalReference, model_core.CreatedObjectTree](
		ctx,
		model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
		util.Must(chunking.NewParameters(16*1024, 8*(16*1024), referenceFormat)),
		objectManager,
		&model_starlark.ValueReaders[object.LocalReference]{},
		model_core.NewSimpleMessage[object.LocalReference](model_starlark_pb.InheritableAttrsView{}),
	)
	defer targetRegistrar.Discard()

	thread := newTestThread(t)
	thread.SetLocal(model_starlark.LabelResolverKey, labelResolver)
	macros, err := execBzlFile(thread, util.Must(label.NewCanonicalLabel("@@macros+//lib:make_rule.bzl")), `
def make_rule(**kwargs):
    return rule(**kwargs)
`, nil)
	require.NoError(t, err)
	globals, err := execBzlFile(thread, util.Must(label.NewCanonicalLabel("@@rules+//:defs.bzl")), bzlFile, macros)
	require.NoError(t, err)

	thread.SetLocal(model_starlark.TargetRegistrarKey, targetRegistrar)
	thread.SetLocal(model_starlark.CanonicalPackageKey, util.Must(label.NewCanonicalPackage("@@main+//foo")))
	thread.SetLocal(model_starlark.ValueEncodingOptionsKey, &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
		Context:                  ctx,
		ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](referenceFormat, encoder),
		ObjectManager:            objectManager,
		ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, referenceFormat)),
	})
	if _, err := eval.Call(thread, globals["my_rule"], eval.Args{
		Named: append([]eval.NamedArg{{Name: "name", Value: eval.String("t")}}, kwargs...),
	}); err != nil {
		return model_starlark_pb.RuleTargetView{}, err
	}
	return getTargetDefinition(t, targetRegistrar, "t").GetRuleTarget(), nil
}

func TestRuleCallInitializerName(t *testing.T) {
	// Initializers may return the name of the target, but are not
	// permitted to change it.
	callRule := func(name string) error {
		_, err := callRuleWithInitializer(t, `
def _impl(ctx):
    pass

def _initializer(name):
    return {"name": `+name+`}

my_rule = rule(implementation = _impl, initializer = _initializer)
`)
		return err
	}

	require.NoError(t, callRule(`name`))
	for _, name := range []string{`name + "_other"`, `None`, `123`} {
		require.EqualError(t, callRule(name), "initializer cannot change the name of the target", name)
	}
}

func TestRuleCallInitializerRestrictions(t *testing.T) {
	// Initializers should not be able to declare targets, both
	// directly and by calling macros. They should also not be able
	// to inspect the package. Doing so should remain possible after
	// the initializer has run.
	callRule := func(initializerBody string) error {
		_, err := callRuleWithInitializer(t, `
def _impl(ctx):
    pass

other_rule = rule(implementation = _impl)

def legacy_macro(name):
    other_rule(name = name)

def _symbolic_macro_impl(name, visibility):
    pass

symbolic_macro = macro(implementation = _symbolic_macro_impl)

def _initializer(name):
    `+initializerBody+`
    return {}

rule_with_initializer = rule(implementation = _impl, initializer = _initializer)

def my_rule(name):
    rule_with_initializer(name = name)
    other_rule(name = name + "_after")
    symbolic_macro(name = name + "_macro")
    native.package_name()
`)
		return err
	}

	for _, call := range []string{
		`pass`,
		`native.package_relative_label(":x")`,
		`select({"//conditions:default": "x"})`,
	} {
		require.NoError(t, callRule(call), call)
	}
	for _, call := range []string{
		`other_rule(name = name + "_x")`,
		`legacy_macro(name = name + "_x")`,
		`symbolic_macro(name = name + "_x")`,
		`native.alias(name = name + "_x", actual = ":y")`,
		`native.exports_files(["x"])`,
		`native.label_flag(name = name + "_x", build_setting_default = ":y")`,
		`native.label_setting(name = name + "_x", build_setting_default = ":y")`,
		`native.package_group(name = name + "_x")`,
		`native.test_suite(name = name + "_x")`,

		`native.existing_rule(name)`,
		`native.existing_rules()`,
		`native.glob(["*.txt"])`,
		`native.module_name()`,
		`native.module_version()`,
		`native.package_name()`,
		`native.repo_name()`,
		`native.subpackages(include = ["*"])`,
	} {
		require.ErrorContains(t, callRule(call), "function cannot be called from within the initializer of a rule", call)
	}
}

func TestRuleCallMandatoryAttr(t *testing.T) {
	callRule := func(ruleArgs string, kwargs ...eval.NamedArg) (model_starlark_pb.RuleTargetView, error) {
		return callRuleWithInitializer(t, `
def _impl(ctx):
    pass

def _initializer(name, **kwargs):
    return {"a": kwargs.get("a", True)}

def _empty_initializer(name, **kwargs):
    return {}

def _none_initializer(name, **kwargs):
    return {"a": None}

my_rule = rule(
    implementation = _impl,
    attrs = {"a": attr.bool(mandatory = True)},
    needs = [],
    `+ruleArgs+`
)
`, kwargs...)
	}
	requireValue := func(t *testing.T, expected bool, ruleTarget model_starlark_pb.RuleTargetView, msgAndArgs ...any) {
		t.Helper()
		require.Equal(t, 1, ruleTarget.GetAttrValues().Len(), msgAndArgs...)
		protorecordtest.RequireEqual(
			t,
			(&model_starlark_pb.RuleTarget_AttrValueBuilder{}).
				SetValueParts(protorecord.BuildRepeatedMessage((&model_starlark_pb.Select_GroupBuilder{}).
					SetNoMatchValue((&model_starlark_pb.ValueBuilder{}).SetBool(expected).Build()).Build())),
			ruleTarget.GetAttrValues().At(0),
			msgAndArgs...,
		)
	}
	explicitValue := eval.NamedArg{Name: "a", Value: eval.False}

	t.Run("Provided", func(t *testing.T) {
		for _, ruleArgs := range []string{
			"",
			"initializer = _initializer",
			"initializer = _empty_initializer",
		} {
			ruleTarget, err := callRule(ruleArgs, explicitValue)
			require.NoError(t, err, ruleArgs)
			requireValue(t, false, ruleTarget, ruleArgs)
		}
	})

	t.Run("SetByInitializer", func(t *testing.T) {
		ruleTarget, err := callRule("initializer = _initializer")
		require.NoError(t, err)
		requireValue(t, true, ruleTarget)
	})

	t.Run("Missing", func(t *testing.T) {
		for _, ruleArgs := range []string{
			"",
			"initializer = _empty_initializer",
			"initializer = _none_initializer",
		} {
			_, err := callRule(ruleArgs)
			require.EqualError(t, err, "missing value for mandatory attribute \"a\"", ruleArgs)
		}
	})

	t.Run("None", func(t *testing.T) {
		// Setting an attr to None is equivalent to not
		// providing it, also if done by the initializer.
		_, err := callRule("", eval.NamedArg{Name: "a", Value: eval.None})
		require.EqualError(t, err, "missing value for mandatory attribute \"a\"")
		_, err = callRule("initializer = _none_initializer", explicitValue)
		require.EqualError(t, err, "missing value for mandatory attribute \"a\"")
	})
}

func TestRuleCallInitializerReturnsNone(t *testing.T) {
	// Unlike Bazel, initializers that don't return a value are
	// rejected, even if there is nothing for them to set.
	_, err := callRuleWithInitializer(t, `
def _impl(ctx):
    pass

def _initializer(name):
    pass

my_rule = rule(implementation = _impl, initializer = _initializer)
`)
	require.EqualError(t, err, "initializer has to return a dict of attr names to values: got NoneType, want dict")
}

func TestRuleCallInitializerLabels(t *testing.T) {
	newLabelValue := func(l string) *model_starlark_pb.ValueBuilder {
		return (&model_starlark_pb.ValueBuilder{}).SetLabel(l)
	}
	newLabelListValue := func(labels ...string) *model_starlark_pb.ValueBuilder {
		elements := make([]protorecord.Built[model_starlark_pb.ValueListView], 0, len(labels))
		for _, l := range labels {
			elements = append(elements, (&model_starlark_pb.ValueListBuilder{}).
				SetLeaf(newLabelValue(l).Build()).Build())
		}
		return (&model_starlark_pb.ValueBuilder{}).
			SetList((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
				SetElements(protorecord.BuildRepeatedMessage(elements...)).Build())
	}
	newDictEntry := func(key, value string) protorecord.Built[model_starlark_pb.Dict_EntryNodeView] {
		return (&model_starlark_pb.Dict_EntryNodeBuilder{}).
			SetLeaf((&model_starlark_pb.Dict_EntryBuilder{}).
				SetKey(newLabelValue(key).Build()).
				SetValue(newStringValue(value).Build()).Build()).Build()
	}
	newSelectGroup := func(value *model_starlark_pb.ValueBuilder) *model_starlark_pb.Select_GroupBuilder {
		return (&model_starlark_pb.Select_GroupBuilder{}).
			SetNoMatchValue(value.Build())
	}
	requireAttrValue := func(t *testing.T, ruleTarget model_starlark_pb.RuleTargetView, expected ...*model_starlark_pb.Select_GroupBuilder) {
		// "a" is the last attr of the rule, as it may be
		// preceded by "_legacy_any_type_attrs".
		attrValues := ruleTarget.GetAttrValues()
		require.NotZero(t, attrValues.Len())
		protorecordtest.RequireEqual(
			t,
			(&model_starlark_pb.RuleTarget_AttrValueBuilder{}).
				SetValueParts(protorecord.BuildAll(expected)),
			attrValues.At(attrValues.Len()-1),
		)
	}
	stringList := func(elements ...string) eval.Value {
		values := make([]eval.Value, 0, len(elements))
		for _, element := range elements {
			values = append(values, eval.String(element))
		}
		return eval.NewList(values)
	}
	callRule := func(t *testing.T, ruleFunction, attr, initializerBody string, value eval.Value) (model_starlark_pb.RuleTargetView, error) {
		return callRuleWithInitializer(t, `
def _impl(ctx):
    pass

def _initializer(name, **kwargs):
`+initializerBody+`

my_rule = `+ruleFunction+`(
    implementation = _impl,
    attrs = {"a": `+attr+`},
    initializer = _initializer,
    needs = [],
)
`, eval.NamedArg{Name: "a", Value: value})
	}

	t.Run("PassedThrough", func(t *testing.T) {
		// Labels provided by the caller are resolved relative
		// to the package containing the target. Initializers
		// should observe them as Labels, so that this also
		// holds for ones that place them in new lists, like
		// dynamic_deps_initializer() in rules_cc.
		ruleTarget, err := callRule(t, "rule", "attr.label_list()", `
    for dep in kwargs["a"]:
        if type(dep) != "Label":
            fail("got", type(dep))
    all_deps = []
    all_deps += kwargs["a"]
    kwargs["a"] = all_deps
    return kwargs`, stringList(":dep", "//bar:dep", "@from_main//:dep"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelListValue(
			"@@main+//foo:dep", "@@main+//bar:dep", "@@dep_of_main+//:dep",
		)))
	})

	t.Run("NotReturned", func(t *testing.T) {
		// Attrs that are not returned by the initializer keep
		// the value provided by the caller.
		ruleTarget, err := callRule(t, "rule", "attr.label_list()", `
    return {}`, stringList(":dep", "@from_main//:dep"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelListValue(
			"@@main+//foo:dep", "@@dep_of_main+//:dep",
		)))
	})

	t.Run("Added", func(t *testing.T) {
		// Strings that are added by the initializer are
		// resolved relative to the .bzl file calling rule().
		ruleTarget, err := callRule(t, "rule", "attr.label_list()", `
    return {"a": kwargs["a"] + [":extra", "//bar:extra", "@from_rules//:extra"]}`, stringList(":dep"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelListValue(
			"@@main+//foo:dep",
			"@@rules+//:extra", "@@rules+//bar:extra", "@@dep_of_rules+//:extra",
		)))
	})

	t.Run("AddedCalledFromOtherFile", func(t *testing.T) {
		// If the .bzl file that calls rule() differs from the
		// one that declares the rule, the former should be used.
		ruleTarget, err := callRule(t, "make_rule", "attr.label_list()", `
    return {"a": kwargs["a"] + [":extra", "@from_macros//:extra"]}`, stringList(":dep"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelListValue(
			"@@main+//foo:dep",
			"@@macros+//lib:extra", "@@dep_of_macros+//:extra",
		)))
	})

	t.Run("Select", func(t *testing.T) {
		ruleTarget, err := callRule(t, "rule", "attr.label_list()", `
    if type(kwargs["a"]) != "select":
        fail("got", type(kwargs["a"]))
    return {"a": kwargs["a"] + [":extra"]}`, model_starlark.NewSelect[object.LocalReference, model_core.CreatedObjectTree](
			[]model_starlark.SelectGroup{model_starlark.NewSelectGroup(
				map[label.ResolvedLabel]eval.Value{
					util.Must(label.NewResolvedLabel("@@main+//:linux")): stringList(":linux_dep"),
				},
				stringList(":other_dep"),
				"",
			)},
			0,
		))
		require.NoError(t, err)
		requireAttrValue(
			t,
			ruleTarget,
			newSelectGroup(newLabelListValue("@@main+//foo:other_dep")).
				SetConditions(protorecord.BuildRepeatedMessage((&model_starlark_pb.Select_ConditionBuilder{}).
					SetConditionIdentifier("@@main+//:linux").
					SetValue(newLabelListValue("@@main+//foo:linux_dep").Build()).Build())),
			newSelectGroup(newLabelListValue("@@rules+//:extra")),
		)
	})

	t.Run("Output", func(t *testing.T) {
		// Outputs always belong to the package containing the
		// target, so that is what they are resolved against.
		ruleTarget, err := callRule(t, "rule", "attr.output()", `
    if type(kwargs["a"]) != "Label":
        fail("got", type(kwargs["a"]))
    return {"a": kwargs["a"].name + ".out"}`, eval.String("a"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelValue("@@main+//foo:a.out")))

		ruleTarget, err = callRule(t, "rule", "attr.output_list()", `
    return {"a": kwargs["a"] + ["b.out"]}`, stringList("a.out"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelListValue("@@main+//foo:a.out", "@@main+//foo:b.out")))
	})

	t.Run("InvalidLabel", func(t *testing.T) {
		_, err := callRule(t, "rule", "attr.label()", `
    fail("initializer should not be called")`, eval.String("//foo//bar"))
		require.ErrorContains(t, err, "invalid argument \"a\"")
	})

	t.Run("SelectAdded", func(t *testing.T) {
		// Conditions of calls to select() made by the
		// initializer should be resolved relative to the same
		// package as the values.
		ruleTarget, err := callRule(t, "make_rule", "attr.label_list()", `
    return {"a": select({":linux": [":extra"]})}`, stringList(":dep"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, (&model_starlark_pb.Select_GroupBuilder{}).
			SetConditions(protorecord.BuildRepeatedMessage((&model_starlark_pb.Select_ConditionBuilder{}).
				SetConditionIdentifier("@@macros+//lib:linux").
				SetValue(newLabelListValue("@@macros+//lib:extra").Build()).Build())))
	})

	t.Run("DictKeys", func(t *testing.T) {
		dict := eval.NewDict()
		require.NoError(t, dict.SetKey(newTestThread(t), eval.String(":dep"), eval.String("x")))
		ruleTarget, err := callRule(t, "rule", "attr.label_keyed_string_dict()", `
    if [type(k) for k in kwargs["a"]] != ["Label"]:
        fail("got", kwargs["a"])
    return {"a": kwargs["a"] | {":extra": "y"}}`, dict)
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup((&model_starlark_pb.ValueBuilder{}).
			SetDict((&model_starlark_pb.DictBuilder{}).
				SetEntries(protorecord.BuildRepeatedMessage(
					newDictEntry("@@main+//foo:dep", "x"),
					newDictEntry("@@rules+//:extra", "y"),
				)).Build())))
	})

	t.Run("None", func(t *testing.T) {
		// None denotes that the attr is not set. If the attr is
		// mandatory, it may still be set by the initializer.
		ruleTarget, err := callRule(t, "rule", "attr.label(mandatory = True)", `
    if kwargs.get("a") != None:
        fail("got", kwargs["a"])
    return {"a": ":extra"}`, eval.None)
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelValue("@@rules+//:extra")))
	})

	t.Run("OtherTypes", func(t *testing.T) {
		// Values are also converted if the attr does not
		// contain any labels.
		ruleTarget, err := callRule(t, "rule", "attr.bool()", `
    if type(kwargs["a"]) != "bool":
        fail("got", type(kwargs["a"]))
    return kwargs`, eval.MakeInt(1))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup((&model_starlark_pb.ValueBuilder{}).SetBool(true)))

		_, err = callRule(t, "rule", "attr.int()", `
    fail("initializer should not be called")`, eval.True)
		require.ErrorContains(t, err, "invalid argument \"a\"")
	})

	t.Run("LegacyAnyType", func(t *testing.T) {
		// Values of attrs listed in "_legacy_any_type_attrs"
		// should be provided as is. If returned in the form of
		// strings, labels are resolved relative to the package
		// containing the target. This is used by java_toolchain()
		// to accept lists containing a single label.
		ruleTarget, err := callRule(t, "rule", `attr.label(), "_legacy_any_type_attrs": attr.string_list(default = ["a"])`, `
    return {"a": kwargs["a"][0]}`, stringList(":dep"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup(newLabelValue("@@main+//foo:dep")))

		// The same should hold for conditions of calls to
		// select() made by the initializer.
		ruleTarget, err = callRule(t, "rule", `attr.label(), "_legacy_any_type_attrs": attr.string_list(default = ["a"])`, `
    return {"a": select({":linux": ":extra"})}`, eval.String(":dep"))
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, (&model_starlark_pb.Select_GroupBuilder{}).
			SetConditions(protorecord.BuildRepeatedMessage((&model_starlark_pb.Select_ConditionBuilder{}).
				SetConditionIdentifier("@@main+//foo:linux").
				SetValue(newLabelValue("@@main+//foo:extra").Build()).Build())))

		// This is also what genrule() uses to accept booleans.
		ruleTarget, err = callRule(t, "rule", `attr.int(), "_legacy_any_type_attrs": attr.string_list(default = ["a"])`, `
    return {"a": int(kwargs["a"])}`, eval.True)
		require.NoError(t, err)
		requireAttrValue(t, ruleTarget, newSelectGroup((&model_starlark_pb.ValueBuilder{}).SetInt([]byte{1})))
	})
}

func TestRuleInitializerEncoding(t *testing.T) {
	// Options of the initializer that are derived from the call to
	// rule() should be preserved when storing the rule.
	ctrl := gomock.NewController(t)
	thread := newTestThread(t)
	thread.SetLocal(model_starlark.LabelResolverKey, NewMockLabelResolver(ctrl))
	globals, err := execBzlFile(thread, util.Must(label.NewCanonicalLabel("@@rules+//pkg:defs.bzl")), `
def _impl(ctx):
    pass

def _initializer(name):
    return {}

my_rule = rule(
    implementation = _impl,
    attrs = {"_legacy_any_type_attrs": attr.string_list(default = ["b", "a"])},
    initializer = _initializer,
)
`, nil)
	require.NoError(t, err)

	identifier := util.Must(label.NewCanonicalStarlarkIdentifier("@@rules+//pkg:defs.bzl%my_rule"))
	encodedRule, err := encodeValueView(globals["my_rule"].(model_starlark.EncodableValue[object.LocalReference, model_core.CreatedObjectTree]).EncodeValue(
		thread,
		&identifier,
		model_starlark.NewValueEncodingContext(&model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
			Context:                  t.Context(),
			ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](object.SHA256V1ReferenceFormat, model_encoding.NewChainedDeterministicBinaryEncoder(nil)),
			ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, object.SHA256V1ReferenceFormat)),
		}),
	))
	require.NoError(t, err)

	initializer, err := model_starlark.NewProtoRuleDefinition[object.LocalReference, model_core.CreatedObjectTree](
		model_core.Nested(encodedRule.Decay(), encodedRule.Message.GetRule().GetDefinition()),
	).GetInitializer(thread)
	require.NoError(t, err)
	require.Equal(t, "_initializer", initializer.Function.Name())
	require.Equal(t, util.Must(label.NewCanonicalPackage("@@rules+//pkg")), initializer.BasePackage)
	require.Equal(t, []string{"a", "b"}, initializer.UnconvertedAttrs)
}
