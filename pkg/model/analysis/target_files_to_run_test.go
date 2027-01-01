package analysis_test

import (
	"context"
	"fmt"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/spill"
	"bonanza.build/pkg/model/evaluation"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_core_btree_pb "bonanza.build/pkg/proto/model/core/btree"
	model_core_spill_pb "bonanza.build/pkg/proto/model/core/spill"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

// newTestSpillableRunfiles returns the value of one of the runfiles
// fields of TargetFilesToRun, which is not set if there are none.
func newTestSpillableRunfiles(elements ...protorecord.Built[model_starlark_pb.ValueListView]) protorecord.Built[model_core_spill_pb.SpillableListView[model_analysis_pb.TargetFilesToRun_ValueView, model_starlark_pb.ValueListView]] {
	if len(elements) == 0 {
		return protorecord.Built[model_core_spill_pb.SpillableListView[model_analysis_pb.TargetFilesToRun_ValueView, model_starlark_pb.ValueListView]]{}
	}
	return (&model_core_spill_pb.SpillableListBuilder[model_analysis_pb.TargetFilesToRun_ValueView, model_starlark_pb.ValueListView]{}).
		SetInline((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
			SetElements(protorecord.BuildRepeatedMessage(elements...)).Build()).Build()
}

func TestTargetFilesToRun(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	newElement := func(value *model_starlark_pb.ValueBuilder) protorecord.Built[model_starlark_pb.ValueListView] {
		return (&model_starlark_pb.ValueListBuilder{}).SetLeaf(value.Build()).Build()
	}
	newFile := func(label string) protorecord.Built[model_starlark_pb.FileView] {
		return (&model_starlark_pb.FileBuilder{}).SetLabel(label).Build()
	}
	newFileValue := func(label string) *model_starlark_pb.ValueBuilder {
		return (&model_starlark_pb.ValueBuilder{}).SetFile(newFile(label))
	}
	newDepset := func(elements ...protorecord.Built[model_starlark_pb.ValueListView]) *model_starlark_pb.ValueBuilder {
		return (&model_starlark_pb.ValueBuilder{}).
			SetDepset((&model_starlark_pb.DepsetBuilder{}).
				SetElements(protorecord.BuildRepeatedMessage(elements...)).Build())
	}
	// Runfiles that are stored in a separate object.
	newParent := func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.Built[model_starlark_pb.ValueListView] {
		return (&model_starlark_pb.ValueListBuilder{}).
			SetParent((&model_core_btree_pb.Node_ParentBuilder[model_starlark_pb.ValueView, model_starlark_pb.ValueListSummaryView]{}).
				SetReference(attachObject(patcher, newObject(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.Built[list_pb.ListView[model_starlark_pb.ValueListView]] {
					return (&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
						SetElements(protorecord.BuildRepeatedMessage(newElement(newFileValue("@@data+//:nested")))).Build()
				})).Build()).Build()).Build()
	}

	// The target should be forwarded in its entirety, including any
	// aspects that are applied to it.
	target := (&model_analysis_pb.TargetIdBuilder{}).
		SetLabel("@@tool+//:tool").
		SetVariant(newTestTargetVariant([]*model_starlark_pb.AppliedAspectBuilder{
			(&model_starlark_pb.AppliedAspectBuilder{}).SetIdentifier("@@rules+//:defs.bzl%aspect"),
		}).Build()).
		Build()
	compute := func(configuredTarget model_core.Message[model_analysis_pb.ConfiguredTarget_ValueView, model_core.CreatedObjectTree]) (model_core.PatchedMessage[*model_analysis_pb.TargetFilesToRun_ValueBuilder, model_core.CreatedObjectTree], error) {
		e := NewMockTargetFilesToRunEnvironmentForTesting(ctrl)
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).AnyTimes()
		e.EXPECT().CaptureCreatedObject(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, createdObject model_core.CreatedObject[model_core.CreatedObjectTree]) (model_core.CreatedObjectTree, error) {
				return model_core.CreatedObjectTree(createdObject), nil
			}).AnyTimes()
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true)
		e.EXPECT().GetStarlarkValueEncodersObject(gomock.Any()).Return(bct.newStarlarkValueEncoders(), true)
		e.EXPECT().GetConfiguredTargetValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ConfiguredTarget_KeyBuilder {
				return (&model_analysis_pb.ConfiguredTarget_KeyBuilder{}).SetTarget(target)
			}),
		).Return(configuredTarget)
		return bct.computer.ComputeTargetFilesToRunValue(
			ctx,
			testMessageBuilderView[model_analysis_pb.TargetFilesToRun_KeyView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.TargetFilesToRun_KeyBuilder{}).SetTarget(target))),
			e,
		)
	}
	newConfiguredTarget := func(executable *model_starlark_pb.ValueBuilder, symlinks ...protorecord.Built[model_starlark_pb.ValueListView]) model_core.Message[model_analysis_pb.ConfiguredTarget_ValueView, model_core.CreatedObjectTree] {
		return newBuilderView[model_analysis_pb.ConfiguredTarget_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ConfiguredTarget_ValueBuilder {
			return (&model_analysis_pb.ConfiguredTarget_ValueBuilder{}).
				SetAnalyzedTarget((&model_analysis_pb.AnalyzedTargetBuilder{}).
					SetProviderInstances(protorecord.BuildRepeatedMessage(
						(&model_starlark_pb.StructBuilder{}).
							SetProviderInstanceProperties((&model_starlark_pb.Provider_InstancePropertiesBuilder{}).
								SetProviderIdentifier("@@builtins_core+//:exports.bzl%DefaultInfo").Build()).
							SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).
								SetKeys(protorecord.BuildRepeatedString("files_to_run")).
								SetValues(protorecord.BuildRepeatedMessage(
									newElement((&model_starlark_pb.ValueBuilder{}).
										SetStruct((&model_starlark_pb.StructBuilder{}).
											SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).
												SetKeys(protorecord.BuildRepeatedString(
													"_runfiles_files",
													"_runfiles_root_symlinks",
													"_runfiles_symlinks",
													"executable",
												)).
												SetValues(protorecord.BuildRepeatedMessage(
													newElement(newDepset(newParent(patcher), newElement(newFileValue("@@data+//:file")))),
													newElement(newDepset(newElement(newFileValue("@@data+//:root_symlink")))),
													newElement(newDepset(symlinks...)),
													newElement(executable),
												)).Build()).Build())),
								)).Build()).Build(),
					)).Build())
		})
	}

	t.Run("MissingConfiguredTarget", func(t *testing.T) {
		_, err := compute(model_core.Message[model_analysis_pb.ConfiguredTarget_ValueView, model_core.CreatedObjectTree]{})
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("NoExecutable", func(t *testing.T) {
		_, err := compute(newConfiguredTarget((&model_starlark_pb.ValueBuilder{}).SetNone((&wellknown.EmptyBuilder{}).Build())))
		require.EqualError(t, err, "target with label \"@@tool+//:tool\" does not provide an executable")
	})

	t.Run("Success", func(t *testing.T) {
		value, err := compute(newConfiguredTarget(newFileValue("@@tool+//:tool"), newElement(newFileValue("@@data+//:symlink"))))
		require.NoError(t, err)
		requireEqualPatchedBuilders(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
			return (&model_analysis_pb.TargetFilesToRun_ValueBuilder{}).
				SetExecutable(newFile("@@tool+//:tool")).
				SetRunfilesFiles(newTestSpillableRunfiles(newParent(patcher), newElement(newFileValue("@@data+//:file")))).
				SetRunfilesSymlinks(newTestSpillableRunfiles(newElement(newFileValue("@@data+//:symlink")))).
				SetRunfilesRootSymlinks(newTestSpillableRunfiles(newElement(newFileValue("@@data+//:root_symlink"))))
		}, value)
	})

	t.Run("NoSymlinks", func(t *testing.T) {
		// Fields should be left unset if there are no runfiles.
		value, err := compute(newConfiguredTarget(newFileValue("@@tool+//:tool")))
		require.NoError(t, err)
		requireEqualPatchedBuilders(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
			return (&model_analysis_pb.TargetFilesToRun_ValueBuilder{}).
				SetExecutable(newFile("@@tool+//:tool")).
				SetRunfilesFiles(newTestSpillableRunfiles(newParent(patcher), newElement(newFileValue("@@data+//:file")))).
				SetRunfilesRootSymlinks(newTestSpillableRunfiles(newElement(newFileValue("@@data+//:root_symlink"))))
		}, value)
	})

	t.Run("Spilled", func(t *testing.T) {
		// If the runfiles are large, they should be stored in a
		// separate object, so that the value remains small.
		var symlinks []protorecord.Built[model_starlark_pb.ValueListView]
		for i := range 5000 {
			symlinks = append(symlinks, newElement(newFileValue(fmt.Sprintf("@@data+//:symlink%d", i))))
		}
		patchedValue, err := compute(newConfiguredTarget(newFileValue("@@tool+//:tool"), symlinks...))
		require.NoError(t, err)
		value := newBuilderView[model_analysis_pb.TargetFilesToRun_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
			return patchedValue.Merge(patcher)
		})
		// As the runfiles files refer to another object, they
		// should be stored inline, so that the height of the
		// value does not increase.
		require.Equal(t, model_core_spill_pb.Spillable_Inline_case, value.Message.GetRunfilesFiles().WhichLocation())
		require.Equal(t, model_core_spill_pb.Spillable_Spilled_case, value.Message.GetRunfilesSymlinks().WhichLocation())
		require.Equal(t, model_core_spill_pb.Spillable_Spilled_case, value.Message.GetRunfilesRootSymlinks().WhichLocation())

		actualSymlinks, err := spill.GetList(ctx, bct.newAnalysisEncoders().Readers.TargetFilesToRun, value, model_analysis_pb.TargetFilesToRun_ValueView.GetRunfilesSymlinks)
		require.NoError(t, err)
		require.Equal(t, len(symlinks), actualSymlinks.Message.Len())
		require.Equal(t, "@@data+//:symlink4999", actualSymlinks.Message.At(4999).GetLeaf().GetFile().GetLabel())
	})
}
