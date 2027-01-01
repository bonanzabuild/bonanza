package analysis

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/spill"
	"bonanza.build/pkg/model/evaluation"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_parser "bonanza.build/pkg/model/parser"
	model_starlark "bonanza.build/pkg/model/starlark"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

var (
	componentMainWorkspaceName = path.MustNewComponent("_main")

	// Directories relative to which paths of symlinks are resolved.
	// Paths of regular symlinks are relative to the main workspace,
	// while those of root symlinks are relative to the runfiles
	// directory.
	runfilesSymlinksBasePath     = (*model_starlark.BarePath)(nil).Append(componentMainWorkspaceName)
	runfilesRootSymlinksBasePath = (*model_starlark.BarePath)(nil)
)

// visitRunfilesSymlinks iterates over all symlinks in a depset of
// SymlinkEntry structs. Paths of the symlinks are resolved relative to
// basePath, which is in turn relative to the runfiles directory. They
// may contain ".." components, as rules tend to use File.short_path,
// which starts with "../${repo}/".
//
// The visitor is called with the original path of the symlink, the
// resolved path relative to the runfiles directory, and its target. If
// it returns evaluation.ErrMissingDependency, iteration continues, so
// that as many dependencies as possible are requested.
func visitRunfilesSymlinks[TReference object.BasicReference](
	ctx context.Context,
	valueReaders *model_starlark.ValueReaders[TReference],
	symlinks model_core.Message[protorecord.RepeatedMessage[model_starlark_pb.ValueListView], TReference],
	basePath *model_starlark.BarePath,
	visitor func(pathStr string, symlinkPath path.ComponentPath, targetFile model_core.Message[model_starlark_pb.FileView, TReference]) error,
) error {
	missingDependencies := false
	var errIter error
	for entry := range model_starlark.AllListLeafElementsSkippingDuplicateParents(
		ctx,
		valueReaders.ListView,
		symlinks,
		map[model_core.Decodable[object.LocalReference]]struct{}{},
		&errIter,
	) {
		if entry.Message.WhichKind() != model_starlark_pb.Value_Struct_case {
			return errors.New("symlink entry is not a struct")
		}
		fields := model_core.Nested(entry, entry.Message.GetStruct().GetFields())
		pathValue, err := model_starlark.GetStructFieldValue(ctx, valueReaders.ListView, fields, "path")
		if err != nil {
			return fmt.Errorf("failed to get field \"path\" of symlink entry: %w", err)
		}
		pathStr, ok, err := model_starlark.GetString(ctx, valueReaders.FileReader, pathValue, 1<<16)
		if err != nil {
			return fmt.Errorf("failed to read path of symlink entry: %w", err)
		}
		if !ok {
			return errors.New("field \"path\" of symlink entry is not a string")
		}
		targetFileValue, err := model_starlark.GetStructFieldValue(ctx, valueReaders.ListView, fields, "target_file")
		if err != nil {
			return fmt.Errorf("failed to get field \"target_file\" of symlink %#v: %w", pathStr, err)
		}
		if targetFileValue.Message.WhichKind() != model_starlark_pb.Value_File_case {
			return fmt.Errorf("field \"target_file\" of symlink %#v is not a file", pathStr)
		}
		targetFile := model_core.Nested(targetFileValue, targetFileValue.Message.GetFile())

		// Like Bazel, remove ".." components lexically. As the
		// runfiles directory is still under construction, there
		// are no symlinks against which they can be resolved.
		resolver := model_starlark.PathResolver{CurrentPath: basePath}
		if err := path.Resolve(path.UNIXFormat.NewParser(pathStr), path.NewRelativeScopeWalker(&resolver)); err != nil {
			return fmt.Errorf("failed to resolve path of symlink %#v: %w", pathStr, err)
		}
		symlinkPath := resolver.CurrentPath.GetRelativeTo(nil)
		if len(symlinkPath) == 0 {
			return fmt.Errorf("path of symlink %#v resolves to the runfiles directory", pathStr)
		}

		if err := visitor(pathStr, symlinkPath, targetFile); err != nil {
			if errors.Is(err, evaluation.ErrMissingDependency) {
				missingDependencies = true
				continue
			}
			return err
		}
	}
	if errIter != nil {
		return errIter
	}
	if missingDependencies {
		return evaluation.ErrMissingDependency
	}
	return nil
}

// addRunfilesSymlinksToMergedDirectory adds all symlinks in a depset of
// SymlinkEntry structs to a runfiles directory.
//
// The target of each symlink is placed in the runfiles directory as
// well, at the same location as if it were a regular runfile. This
// ensures that the runfiles directory is self-contained.
//
// Unlike Bazel, which lets one of the entries silently take
// precedence, it is not permitted for symlinks to conflict with each
// other or with regular runfiles.
func addRunfilesSymlinksToMergedDirectory[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata](
	ctx context.Context,
	e addFilesToMergedDirectoryEnvironment[TReference, TMetadata],
	valueReaders *model_starlark.ValueReaders[TReference],
	directoryEntriesReader model_parser.MessageObjectReader[TReference, list_pb.ListView[model_filesystem_pb.DirectoryEntryView]],
	symlinks model_core.Message[protorecord.RepeatedMessage[model_starlark_pb.ValueListView], TReference],
	basePath *model_starlark.BarePath,
	runfilesDirectory *model_filesystem.MergedDirectory[TReference],
) error {
	return visitRunfilesSymlinks(ctx, valueReaders, symlinks, basePath, func(pathStr string, symlinkPath path.ComponentPath, targetFile model_core.Message[model_starlark_pb.FileView, TReference]) error {
		if err := addFileToMergedDirectory(ctx, e, directoryEntriesReader, targetFile, runfilesDirectory, model_analysis_pb.DirectoryLayout_RUNFILES); err != nil {
			return fmt.Errorf("failed to add target of symlink %#v: %w", pathStr, err)
		}
		targetPath, err := model_starlark.FileGetRunfilesPath(targetFile)
		if err != nil {
			return fmt.Errorf("failed to get path of target of symlink %#v: %w", pathStr, err)
		}
		if slices.Equal(symlinkPath, targetPath) {
			// Target already resides at the desired location.
			// Adding a symlink would cause it to refer to
			// itself.
			return nil
		}

		symlinkDirectoryPath := symlinkPath[:len(symlinkPath)-1]
		symlinkDirectory := runfilesDirectory
		for _, component := range symlinkDirectoryPath {
			symlinkDirectory = symlinkDirectory.GetOrCreateDirectory(component)
		}
		if err := symlinkDirectory.AddSymlink(
			symlinkPath[len(symlinkPath)-1],
			targetPath.RelativeToReversible(symlinkDirectoryPath),
		); err != nil {
			return fmt.Errorf("failed to create symlink %#v: %w", pathStr, err)
		}
		return nil
	})
}

func (*baseComputer[TReference, TMetadata]) ComputeToolRootValue(ctx context.Context, key model_core.Message[model_analysis_pb.ToolRoot_KeyView, TReference], e ToolRootEnvironment[TReference, TMetadata]) (PatchedToolRootValue[TMetadata], error) {
	analysisReaders, gotAnalysisReaders := getAnalysisReaders(e)
	valueReaders, gotValueReaders := getStarlarkValueReaders(e)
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
		!gotValueReaders ||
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
	runfilesSymlinks, err := spill.GetList(ctx, analysisReaders.TargetFilesToRun, filesToRun, model_analysis_pb.TargetFilesToRun_ValueView.GetRunfilesSymlinks)
	if err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to get runfiles symlinks: %w", err)
	}
	runfilesRootSymlinks, err := spill.GetList(ctx, analysisReaders.TargetFilesToRun, filesToRun, model_analysis_pb.TargetFilesToRun_ValueView.GetRunfilesRootSymlinks)
	if err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to get runfiles root symlinks: %w", err)
	}

	var rootDirectory model_filesystem.MergedDirectory[TReference]

	// Add the _repo_mapping file. As the path of this file already
	// lies inside the runfiles directory, it can be merged as is. Do
	// this before adding any runfiles, so that it can be computed in
	// parallel with building the runfiles.
	repoMappingFile, ok := model_starlark.FileGetRunfilesRepoMapping(executable)
	if !ok {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("executable %#v is a source file, which cannot have a runfiles directory", executable.Message.GetLabel())
	}
	repoMappingErr := addFileToMergedDirectory(
		ctx,
		e,
		directoryReaders.DirectoryEntries,
		repoMappingFile,
		&rootDirectory,
		model_analysis_pb.DirectoryLayout_INPUT_ROOT,
	)
	if repoMappingErr != nil && !errors.Is(repoMappingErr, evaluation.ErrMissingDependency) {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to add repo mapping: %w", repoMappingErr)
	}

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
		path.MustNewComponent(executablePath[len(executablePath)-1].String() + model_starlark.RunfilesDirectorySuffix),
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

	// Add symlinks.
	if err := addRunfilesSymlinksToMergedDirectory(
		ctx,
		e,
		valueReaders,
		directoryReaders.DirectoryEntries,
		runfilesSymlinks,
		runfilesSymlinksBasePath,
		runfilesDirectory,
	); err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to add runfiles symlinks: %w", err)
	}
	if err := addRunfilesSymlinksToMergedDirectory(
		ctx,
		e,
		valueReaders,
		directoryReaders.DirectoryEntries,
		runfilesRootSymlinks,
		runfilesRootSymlinksBasePath,
		runfilesDirectory,
	); err != nil {
		return PatchedToolRootValue[TMetadata]{}, fmt.Errorf("failed to add runfiles root symlinks: %w", err)
	}

	if repoMappingErr != nil {
		return PatchedToolRootValue[TMetadata]{}, repoMappingErr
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
