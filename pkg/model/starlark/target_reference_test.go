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

func TestTargetReferenceProviders(t *testing.T) {
	newProvider := func(identifier string) eval.Value {
		providerIdentifier := util.Must(label.NewCanonicalStarlarkIdentifier(identifier))
		return model_starlark.NewProvider[object.LocalReference, model_core.NoopReferenceMetadata](
			model_starlark.NewProviderInstanceProperties[object.LocalReference, model_core.NoopReferenceMetadata](&providerIdentifier, false, nil, ""),
			/* fields = */ nil,
			/* initFunction = */ nil,
		)
	}

	// Target that only yields an instance of FooInfo.
	target := model_starlark.NewTargetReference(
		util.Must(label.NewResolvedLabel("@@main+//:target")),
		model_starlark.NewConfiguredTargetReference[object.LocalReference, model_core.NoopReferenceMetadata](
			util.Must(label.NewCanonicalLabel("@@main+//:target")),
			"foo_library",
			model_core.NewSimpleMessage[object.LocalReference](protorecordtest.NewRepeatedMessage(
				model_core.MustBuildView[model_starlark_pb.StructView]((&model_starlark_pb.StructBuilder{}).
					SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).Build()).
					SetProviderInstanceProperties((&model_starlark_pb.Provider_InstancePropertiesBuilder{}).
						SetProviderIdentifier("@@rules+//:defs.bzl%FooInfo").Build())),
			)),
		),
	)

	thread := newTestThread(t)
	thread.SetLocal(model_starlark.ValueDecodingOptionsKey, &model_starlark.ValueDecodingOptions[object.LocalReference]{
		Readers: &model_starlark.ValueReaders[object.LocalReference]{},
	})
	_, err := execBzlFile(
		thread,
		util.Must(label.NewCanonicalLabel("@@main+//:test.bzl")),
		`
def check(condition, message):
    if not condition:
        fail(message)

def test():
    # Testing for the presence of a provider must not fail if the
    # target did not yield it.
    check(FooInfo in target, "FooInfo in target")
    check(BarInfo not in target, "BarInfo not in target")
    check(type(target[FooInfo]) == "struct", "target[FooInfo]")

test()
`,
		map[string]eval.Value{
			"BarInfo": newProvider("@@rules+//:defs.bzl%BarInfo"),
			"FooInfo": newProvider("@@rules+//:defs.bzl%FooInfo"),
			"target":  target,
		},
	)
	require.NoError(t, err)

	// Accessing a provider that the target did not yield should
	// fail with a descriptive error.
	_, err = execBzlFile(
		newTestThread(t),
		util.Must(label.NewCanonicalLabel("@@main+//:test.bzl")),
		"target[BarInfo]\n",
		map[string]eval.Value{
			"BarInfo": newProvider("@@rules+//:defs.bzl%BarInfo"),
			"target":  target,
		},
	)
	require.ErrorContains(t, err, "key <provider @@rules+//:defs.bzl%BarInfo> not found in Target")
}

func TestTargetReferenceEncodeValue(t *testing.T) {
	targetLabel := util.Must(label.NewCanonicalLabel("@@main+//:target"))
	for name, configured := range map[string]*model_starlark.ConfiguredTargetReference[object.LocalReference, model_core.CreatedObjectTree]{
		"NotConfigured": nil,
		"RuleTarget": model_starlark.NewConfiguredTargetReference[object.LocalReference, model_core.CreatedObjectTree](
			targetLabel,
			"foo_library",
			model_core.NewSimpleMessage[object.LocalReference](protorecordtest.NewRepeatedMessage[model_starlark_pb.StructView]()),
		),
	} {
		t.Run(name, func(t *testing.T) {
			thread := newTestThread(t)
			expected := (&model_starlark_pb.TargetReferenceBuilder{}).SetOriginalLabel("@@main+//:target")
			if configured != nil {
				expected.SetConfigured((&model_starlark_pb.TargetReference_ConfiguredBuilder{}).
					SetLabel("@@main+//:target").
					SetRuleKind("foo_library").Build())
			}
			expectedValue := model_core.MustBuildView[model_starlark_pb.ValueView]((&model_starlark_pb.ValueBuilder{}).
				SetTargetReference(expected.Build()))

			encodedValue, err := encodeValueView(
				model_starlark.NewTargetReference(targetLabel.AsResolved(), configured).(model_starlark.EncodableValue[object.LocalReference, model_core.CreatedObjectTree]).
					EncodeValue(thread, nil, model_starlark.NewValueEncodingContext(newAttrTestValueEncodingOptions())),
			)
			require.NoError(t, err)
			protorecordtest.RequireEqual(t, expectedValue, encodedValue.Message)

			decodedValue, err := model_starlark.DecodeValue[object.LocalReference, model_core.CreatedObjectTree](
				thread,
				model_core.NewSimpleMessage[object.LocalReference](encodedValue.Message),
				nil,
			)
			require.NoError(t, err)
			reencodedValue, err := encodeValueView(
				decodedValue.(model_starlark.EncodableValue[object.LocalReference, model_core.CreatedObjectTree]).
					EncodeValue(thread, nil, model_starlark.NewValueEncodingContext(newAttrTestValueEncodingOptions())),
			)
			require.NoError(t, err)
			protorecordtest.RequireEqual(t, expectedValue, reencodedValue.Message)
		})
	}
}
