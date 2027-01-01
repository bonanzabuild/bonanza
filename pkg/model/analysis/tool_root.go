package analysis

import (
	"context"
	"errors"
	"fmt"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/spill"
	"bonanza.build/pkg/model/evaluation"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

var componentMainWorkspaceName = path.MustNewComponent("_main")

func (*baseComputer[TReference, TMetadata]) ComputeToolRootValue(ctx context.Context, key model_core.Message[model_analysis_pb.ToolRoot_KeyView, TReference], e ToolRootEnvironment[TReference, TMetadata]) (PatchedToolRootValue[TMetadata], error) {
	analysisReaders, gotAnalysisReaders := getAnalysisReaders(e)
	directoryCreationParameters, gotDirectoryCreationParameters := e.GetDirectoryCreationParametersObject(&model_analysis_pb.DirectoryCreationParameters_KeyBuilder{})
	directoryReaders, gotDirectoryReaders := e.GetDirectoryAccessParametersObject(&model_analysis_pb.DirectoryAccessParameters_KeyBuilder{})
	target := model_core.Nested(key, key.Message.GetTarget())
	filesToRun := e.GetTargetFilesToRunValue(
		model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.TargetFilesToRun_KeyBuilder {
			return (&model_analysis_pb.TargetFilesToRun_KeyBuilder{}).
				SetTarget(model_core.Patch(e, target).Merge(patcher))
		}),
	)
	if !gotAnalysisReaders ||
		!gotDirectoryCreationParameters ||
		!gotDirectoryReaders ||
		!filesToRun.IsSet() {
		return PatchedToolRootValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	executable := model_core.Nested(filesToRun, filesToRun.Message.GetExecutable())
	runfilesFiles, err := spill.GetList(ctx, analysisReaders.TargetFilesToRun, filesToRun, model_analysis_pb.TargetFilesToRun_ValueView.GetRunfilesFiles)
	if err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to get runfiles files: %w", err)
	}

	var rootDirectory model_filesystem.MergedDirectory[TReference]

	// Add the tool's executable.
	if err := addFileToMergedDirectory(
		ctx,
		e,
		directoryReaders.DirectoryEntries,
		executable,
		&rootDirectory,
		model_analysis_pb.DirectoryLayout_INPUT_ROOT,
	); err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to add executable: %w", err)
	}

	// Create the runfiles directory. This must also be done if there
	// are no runfiles, as callers may use it as a working directory.
	executablePath, err := model_starlark.FileGetInputRootPath(executable, nil)
	if err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to get path of executable: %w", err)
	}
	runfilesDirectory := &rootDirectory
	for _, component := range executablePath[:len(executablePath)-1] {
		runfilesDirectory = runfilesDirectory.GetOrCreateDirectory(component)
	}
	runfilesDirectory = runfilesDirectory.GetOrCreateDirectory(
		path.MustNewComponent(executablePath[len(executablePath)-1].String() + ".runfiles"),
	)
	if err := addFilesToMergedDirectory(
		ctx,
		e,
		directoryReaders.DirectoryEntries,
		runfilesFiles,
		runfilesDirectory,
		model_analysis_pb.DirectoryLayout_RUNFILES,
	); err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to add runfiles files: %w", err)
	}

	// Create a ctx.workspace_name == "_main" directory.
	// This is needed to make path lookups of the form
	// "${RUNFILES_DIR}/_main/../${path}" work.
	runfilesDirectory.GetOrCreateDirectory(componentMainWorkspaceName)

	if filesToRun.Message.GetRunfilesSymlinks().IsSet() {
		return PatchedToolRootValue[TMetadata]{}, errors.New("TODO: add runfiles symlinks to the runfiles directory")
	}
	if filesToRun.Message.GetRunfilesRootSymlinks().IsSet() {
		return PatchedToolRootValue[TMetadata]{}, errors.New("TODO: add runfiles root symlinks to the runfiles directory")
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
		return PatchedToolRootValue[TMetadata]{}, err
	}

	patcher := model_core.NewReferencePatcher[TMetadata]()
	value := &model_analysis_pb.ToolRoot_ValueBuilder{}
	model_filesystem.SetCreatedDirectoryEntries(&createdRootDirectory, patcher, value.SetRootDirectory)
	return model_core.NewPatchedMessage(value, patcher), nil
}

// ToolRootEnvironmentForTesting is used to generate mocks for testing
// ComputeToolRootValue().
type ToolRootEnvironmentForTesting ToolRootEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
