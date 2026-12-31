package analysis

import (
	"context"
	"errors"
	"fmt"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/core/spill"
	"bonanza.build/pkg/model/evaluation"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

var componentMainWorkspaceName = path.MustNewComponent("_main")

// TargetActionInputRootEnvironmentForTesting is used to generate mocks
// for testing ComputeTargetActionInputRootValue().
type TargetActionInputRootEnvironmentForTesting TargetActionInputRootEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]

func (*baseComputer[TReference, TMetadata]) ComputeTargetActionInputRootValue(ctx context.Context, key model_core.Message[model_analysis_pb.TargetActionInputRoot_KeyView, TReference], e TargetActionInputRootEnvironment[TReference, TMetadata]) (PatchedTargetActionInputRootValue[TMetadata], error) {
	analysisReaders, gotAnalysisReaders := getAnalysisReaders(e)

	id := model_core.Nested(key, key.Message.GetId())
	if !id.Message.IsSet() {
		return PatchedTargetActionInputRootValue[TMetadata]{}, errors.New("no target action identifier specified")
	}
	targetLabel, err := label.NewCanonicalLabel(id.Message.GetLabel())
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
	directoryCreationParameters, gotDirectoryCreationParameters := e.GetDirectoryCreationParametersObject(&model_analysis_pb.DirectoryCreationParameters_KeyBuilder{})
	directoryReaders, gotDirectoryReaders := e.GetDirectoryAccessParametersObject(&model_analysis_pb.DirectoryAccessParameters_KeyBuilder{})
	fileCreationParametersMessage := e.GetFileCreationParametersValue(&model_analysis_pb.FileCreationParameters_KeyBuilder{})
	rootModuleValue := e.GetRootModuleValue(&model_analysis_pb.RootModule_KeyBuilder{})
	if !action.IsSet() ||
		!gotAnalysisReaders ||
		!gotDirectoryCreationParameters ||
		!gotDirectoryReaders ||
		!fileCreationParametersMessage.IsSet() ||
		!rootModuleValue.IsSet() {
		return PatchedTargetActionInputRootValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	actionDefinition := model_core.Nested(action, action.Message.GetDefinition())
	if !actionDefinition.Message.IsSet() {
		return PatchedTargetActionInputRootValue[TMetadata]{}, errors.New("action definition missing")
	}

	rootModuleName := rootModuleValue.Message.GetRootModuleName()
	rootModule, err := label.NewModule(rootModuleName)
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("invalid root module name %#v: %w", rootModuleName, err)
	}
	mainRepoComponent := rootModule.ToModuleInstance(nil).GetBareCanonicalRepo().ToComponent()

	var rootDirectory model_filesystem.MergedDirectory[TReference]

	// Add empty directories for the output directory of the current
	// package and configuration.
	outputDirectoryPath, err := getPackageOutputDirectoryPath(
		model_core.Nested(id, id.Message.GetVariant().GetConfigurationReference()),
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

	// Add input files.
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
		return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to add input files to input root: %w", err)
	}

	// Add tools.
	tools, err := spill.GetList(ctx, analysisReaders.TargetActionDefinition, actionDefinition, model_analysis_pb.TargetActionDefinitionView.GetTools)
	if err != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to get tools: %w", err)
	}
	type toolRunfiles struct {
		executablePath path.ComponentPath
		directory      *model_filesystem.MergedDirectory[TReference]
	}
	var toolsRunfiles []toolRunfiles
	var errIter error
	for tool := range btree.AllLeaves(ctx, analysisReaders.FilesToRunProviderList, tools, &errIter) {
		toolLeaf := tool.Message

		// Add the tool's executable to the input root.
		executable := model_core.Nested(tool, toolLeaf.GetExecutable())
		if err := addFileToMergedDirectory(
			ctx,
			e,
			directoryReaders.DirectoryEntries,
			executable,
			&rootDirectory,
			model_analysis_pb.DirectoryLayout_INPUT_ROOT,
		); err != nil {
			return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to add tool executable to input root: %w", err)
		}

		// Create the tool's runfiles directory.
		executablePath, err := model_starlark.FileGetInputRootPath(executable, nil)
		if err != nil {
			return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to get path of tool executable: %w", err)
		}
		runfilesDirectory := &rootDirectory
		for _, component := range executablePath[:len(executablePath)-1] {
			runfilesDirectory = runfilesDirectory.GetOrCreateDirectory(component)
		}
		runfilesDirectory = runfilesDirectory.GetOrCreateDirectory(
			path.MustNewComponent(executablePath[len(executablePath)-1].String() + ".runfiles"),
		)
		runfilesFiles, err := spill.GetList(ctx, analysisReaders.FilesToRunProvider, tool, model_analysis_pb.FilesToRunProviderView.GetRunfilesFiles)
		if err != nil {
			return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to get runfiles files of tool with path %#v: %w", executablePath.GetUNIXString(), err)
		}
		if err := addFilesToMergedDirectory(
			ctx,
			e,
			directoryReaders.DirectoryEntries,
			runfilesFiles,
			runfilesDirectory,
			model_analysis_pb.DirectoryLayout_RUNFILES,
		); err != nil {
			return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to add runfiles files of tool with path %#v to input root: %w", executablePath.GetUNIXString(), err)
		}

		toolsRunfiles = append(toolsRunfiles, toolRunfiles{
			executablePath: executablePath,
			directory:      runfilesDirectory,
		})

		// Empty depsets are stored as unset fields.
		//
		// TODO: Once these are supported, entries that Bazel
		// places in "_main" need to be placed in the main
		// repository's directory, as "_main" may be a symbolic
		// link.
		if toolLeaf.GetRunfilesSymlinks().IsSet() {
			return PatchedTargetActionInputRootValue[TMetadata]{}, errors.New("TODO: add runfiles symlinks to the input root")
		}
		if toolLeaf.GetRunfilesRootSymlinks().IsSet() {
			return PatchedTargetActionInputRootValue[TMetadata]{}, errors.New("TODO: add runfiles root symlinks to the input root")
		}
	}
	if errIter != nil {
		return PatchedTargetActionInputRootValue[TMetadata]{}, errIter
	}

	// Unlike Bazel, the main repository is treated like any other
	// module instance. Its runfiles are placed in a directory named
	// after its canonical repo name, as opposed to
	// ctx.workspace_name == "_main". Create a symbolic link, so that
	// paths starting with "_main/" can be resolved.
	//
	// If there are no runfiles in the main repository, create an empty
	// directory instead. This is needed to make path lookups of the
	// form "${RUNFILES_DIR}/_main/../${path}" work, while keeping the
	// name of the root module out of the runfiles directory. This
	// allows projects having different root modules to share action
	// results.
	//
	// This is done after all tools have been added, as tools having
	// the same executable share a runfiles directory.
	for _, runfiles := range toolsRunfiles {
		hasMainRepo, err := runfiles.directory.HasEntry(ctx, directoryReaders.DirectoryEntries, mainRepoComponent)
		if err != nil {
			return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to look up directory of main repository in runfiles directory of tool with path %#v: %w", runfiles.executablePath.GetUNIXString(), err)
		}
		if hasMainRepo {
			if err := runfiles.directory.AddSymlink(
				componentMainWorkspaceName,
				path.ComponentPath{mainRepoComponent},
			); err != nil {
				return PatchedTargetActionInputRootValue[TMetadata]{}, fmt.Errorf("failed to add symbolic link for main repository to runfiles directory of tool with path %#v: %w", runfiles.executablePath.GetUNIXString(), err)
			}
		} else {
			runfiles.directory.GetOrCreateDirectory(componentMainWorkspaceName)
		}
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
