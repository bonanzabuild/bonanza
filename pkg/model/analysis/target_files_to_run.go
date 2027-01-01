package analysis

import (
	"context"
	"fmt"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/spill"
	"bonanza.build/pkg/model/evaluation"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
)

func (c *baseComputer[TReference, TMetadata]) ComputeTargetFilesToRunValue(ctx context.Context, key model_core.Message[model_analysis_pb.TargetFilesToRun_KeyView, TReference], e TargetFilesToRunEnvironment[TReference, TMetadata]) (PatchedTargetFilesToRunValue[TMetadata], error) {
	analysisEncoders, gotAnalysisEncoders := getAnalysisEncoders(e)
	valueReaders, gotValueReaders := getStarlarkValueReaders(e)
	target := model_core.Nested(key, key.Message.GetTarget())
	configuredTarget := e.GetConfiguredTargetValue(
		model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.ConfiguredTarget_KeyBuilder {
			return (&model_analysis_pb.ConfiguredTarget_KeyBuilder{}).
				SetTarget(model_core.Patch(e, target).Merge(patcher))
		}),
	)
	if !gotAnalysisEncoders ||
		!gotValueReaders ||
		!configuredTarget.IsSet() {
		return PatchedTargetFilesToRunValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	targetLabel := target.Message.GetLabel()
	defaultInfoFields, err := getDefaultInfoFields(
		targetLabel,
		model_core.Nested(configuredTarget, configuredTarget.Message.GetAnalyzedTarget().GetProviderInstances()),
	)
	if err != nil {
		return PatchedTargetFilesToRunValue[TMetadata]{}, err
	}
	filesToRun, err := getDefaultInfoFilesToRun(ctx, valueReaders, targetLabel, defaultInfoFields)
	if err != nil {
		return PatchedTargetFilesToRunValue[TMetadata]{}, err
	}
	fields := model_core.Nested(filesToRun, filesToRun.Message.GetFields())

	executable, err := model_starlark.GetStructFieldValue(ctx, valueReaders.ListView, fields, "executable")
	if err != nil {
		return PatchedTargetFilesToRunValue[TMetadata]{}, fmt.Errorf("failed to get field \"executable\" of FilesToRunProvider: %w", err)
	}
	if executable.Message.WhichKind() != model_starlark_pb.Value_File_case {
		return PatchedTargetFilesToRunValue[TMetadata]{}, fmt.Errorf("target with label %#v does not provide an executable", targetLabel)
	}

	// Obtain all runfiles before patching any of them, so that no
	// references need to be discarded upon failure.
	var runfiles [3]model_core.Message[protorecord.RepeatedMessage[model_starlark_pb.ValueListView], TReference]
	for i, fieldName := range []string{"_runfiles_files", "_runfiles_symlinks", "_runfiles_root_symlinks"} {
		v, err := model_starlark.GetStructFieldValue(ctx, valueReaders.ListView, fields, fieldName)
		if err != nil {
			return PatchedTargetFilesToRunValue[TMetadata]{}, fmt.Errorf("failed to get field %#v of FilesToRunProvider: %w", fieldName, err)
		}
		if v.Message.WhichKind() != model_starlark_pb.Value_Depset_case {
			return PatchedTargetFilesToRunValue[TMetadata]{}, fmt.Errorf("field %#v of FilesToRunProvider is not a depset", fieldName)
		}
		runfiles[i] = model_core.Nested(v, v.Message.GetDepset().GetElements())
	}

	return spill.Build(
		ctx,
		spill.Options[TMetadata]{
			Capturer:         e,
			MinimumSizeBytes: c.chunkingParameters.GetMinimumSizeBytes(),
		},
		analysisEncoders.Creators.TargetFilesToRun,
		model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
			return (&model_analysis_pb.TargetFilesToRun_ValueBuilder{}).
				SetExecutable(model_core.Patch(e, model_core.Nested(executable, executable.Message.GetFile())).Merge(patcher))
		}),
		spill.NewListField((*model_analysis_pb.TargetFilesToRun_ValueBuilder).SetRunfilesFiles, model_core.Patch(e, runfiles[0])),
		spill.NewListField((*model_analysis_pb.TargetFilesToRun_ValueBuilder).SetRunfilesSymlinks, model_core.Patch(e, runfiles[1])),
		spill.NewListField((*model_analysis_pb.TargetFilesToRun_ValueBuilder).SetRunfilesRootSymlinks, model_core.Patch(e, runfiles[2])),
	)
}

// TargetFilesToRunEnvironmentForTesting is used to generate mocks for
// testing ComputeTargetFilesToRunValue().
type TargetFilesToRunEnvironmentForTesting TargetFilesToRunEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
