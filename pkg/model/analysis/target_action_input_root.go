package analysis

import (
	"context"
	"errors"
	"fmt"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/spill"
	"bonanza.build/pkg/model/evaluation"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

func (*baseComputer[TReference, TMetadata]) ComputeTargetActionInputRootValue(ctx context.Context, key model_core.Message[model_analysis_pb.TargetActionInputRoot_KeyView, TReference], e TargetActionInputRootEnvironment[TReference, TMetadata]) (PatchedTargetActionInputRootValue[TMetadata], error) {
	analysisReaders, gotAnalysisReaders := getAnalysisReaders(e)

	id := model_core.Nested(key, key.Message.GetId())
	if !id.Message.IsSet() {
		return PatchedTargetActionInputRootValue[TMetadata]{}, errors.New("no target action identifier specified")
	}
	targetLabel, err := label.NewCanonicalLabel(id.Message.GetTarget().GetLabel())
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, errors.New("invalid target label")
	}

	patchedID := model_core.Patch(e, id)
	action := e.GetTargetActionValue(
		model_core.NewPatchedMessage(
			(&model_analysis_pb.TargetAction_KeyBuilder{}).
				SetId(patchedID.Message),
			patchedID.Patcher,
		),
	)
	patchedID = model_core.Patch(e, id)
	command := e.GetTargetActionCommandValue(
		model_core.NewPatchedMessage(
			(&model_analysis_pb.TargetActionCommand_KeyBuilder{}).
				SetId(patchedID.Message),
			patchedID.Patcher,
		),
	)
	directoryCreationParameters, gotDirectoryCreationParameters := e.GetDirectoryCreationParametersObject(&model_analysis_pb.DirectoryCreationParameters_KeyBuilder{})
	directoryReaders, gotDirectoryReaders := e.GetDirectoryAccessParametersObject(&model_analysis_pb.DirectoryAccessParameters_KeyBuilder{})
	if !action.IsSet() ||
		!gotAnalysisReaders ||
		!gotDirectoryCreationParameters ||
		!gotDirectoryReaders {
		return PatchedTargetActionInputRootValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	actionDefinition := model_core.Nested(action, action.Message.GetDefinition())
	if !actionDefinition.Message.IsSet() {
		return PatchedTargetActionInputRootValue[TMetadata]{}, errors.New("action definition missing")
	}

	var rootDirectory model_filesystem.MergedDirectory[TReference]

	// Add empty directories for the output directory of the current
	// package and configuration.
	outputDirectoryPath, err := getPackageOutputDirectoryPath(
		model_core.Nested(id, id.Message.GetTarget().GetVariant().GetConfigurationReference()),
		targetLabel.GetCanonicalPackage(),
		model_analysis_pb.DirectoryLayout_INPUT_ROOT,
	)
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to get package output directory: %w", err)
	}
	outputDirectory := &rootDirectory
	for _, component := range outputDirectoryPath {
		outputDirectory = outputDirectory.GetOrCreateDirectory(component)
	}
	initialOutputDirectory, err := spill.GetList(ctx, analysisReaders.TargetActionDefinition, actionDefinition, model_analysis_pb.TargetActionDefinitionView.GetInitialOutputDirectory)
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to get initial output directory: %w", err)
	}
	outputDirectory.MergeDirectoryContents(initialOutputDirectory)

	// Add param files to which arguments of the command have been
	// spilled, input files and tools. Request all of them before
	// returning, so that they can be computed in parallel.
	missingDependencies := false
	if command.IsSet() {
		for _, paramFile := range command.Message.GetParamFiles().All() {
			name, ok := path.NewComponent(paramFile.GetName())
			if !ok {
				return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("invalid param file name %#v", paramFile.GetName())
			}
			outputDirectory.AddFile(name, model_core.Nested(command, paramFile.GetProperties()))
		}
	} else {
		missingDependencies = true
	}

	inputs, err := spill.GetList(ctx, analysisReaders.TargetActionDefinition, actionDefinition, model_analysis_pb.TargetActionDefinitionView.GetInputs)
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to get input files: %w", err)
	}
	if err := addFilesToMergedDirectory(
		ctx,
		e,
		directoryReaders.DirectoryEntries,
		inputs,
		&rootDirectory,
		model_analysis_pb.DirectoryLayout_INPUT_ROOT,
	); err != nil {
		if !errors.Is(err, evaluation.ErrMissingDependency) {
			return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to add input files to input root: %w", err)
		}
		missingDependencies = true
	}

	for tool := range actionDefinition.Message.GetTools().Values() {
		toolRoot := e.GetToolRootValue(
			model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.ToolRoot_KeyBuilder {
				return (&model_analysis_pb.ToolRoot_KeyBuilder{}).
					SetTarget(model_core.Patch(e, model_core.Nested(actionDefinition, tool)).Merge(patcher))
			}),
		)
		if !toolRoot.IsSet() {
			missingDependencies = true
			continue
		}
		rootDirectory.MergeDirectoryContents(model_core.Nested(toolRoot, toolRoot.Message.GetRootDirectory()))
	}
	if missingDependencies {
		return PatchedTargetActionInputRootValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	createdRootDirectory, err := model_filesystem.CreateMergedDirectory(
		ctx,
		directoryReaders.DirectoryEntries,
		directoryCreationParameters,
		e,
		model_filesystem.MergeConflictPolicyError,
		&rootDirectory,
	)
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, err
	}

	inputRootReference, err := createdRootDirectory.CaptureDirectoryReference(ctx, directoryCreationParameters, e)
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, err
	}
	return model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.TargetActionInputRoot_ValueBuilder {
		return (&model_analysis_pb.TargetActionInputRoot_ValueBuilder{}).
			SetInputRootReference(inputRootReference.Merge(patcher).Build())
	}), nil
}

// TargetActionInputRootEnvironmentForTesting is used to generate mocks
// for unit testing BaseComputer.
type TargetActionInputRootEnvironmentForTesting TargetActionInputRootEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
