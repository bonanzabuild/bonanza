package analysis

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/buildbarn/go-cdc"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
)

var (
	stableWorkspaceStatusFileLabel   = util.Must(label.NewCanonicalLabel("@@builtins_core+//:stable-status.txt"))
	volatileWorkspaceStatusFileLabel = util.Must(label.NewCanonicalLabel("@@builtins_core+//:volatile-status.txt"))
)

// Unlike Bazel, changes to the volatile status file (and files
// transformed from it) invalidate actions that depend on them, as
// Bonanza does not have constant metadata artifacts. TODO: Support
// constant metadata artifacts.
func (baseComputer[TReference, TMetadata]) ComputeWorkspaceStatusValue(ctx context.Context, key model_analysis_pb.WorkspaceStatus_KeyView, e WorkspaceStatusEnvironment[TReference, TMetadata]) (PatchedWorkspaceStatusValue[TMetadata], error) {
	return PatchedWorkspaceStatusValue[TMetadata]{}, errors.New("no workspace status provided")
}

// parseWorkspaceStatusValues parses the key/value pairs contained in a
// workspace status file, in the format used by Bazel's stable-status.txt
// and volatile-status.txt files.
func parseWorkspaceStatusValues(contents string) (map[string]string, error) {
	values := map[string]string{}
	for _, line := range strings.Split(contents, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		key, value, found := strings.Cut(line, " ")
		if !found {
			value = ""
		}
		if key == "" {
			return nil, fmt.Errorf("invalid status line %#v: empty key", line)
		}
		if _, ok := values[key]; ok {
			return nil, fmt.Errorf("duplicate key %#v", key)
		}
		values[key] = value
	}
	return values, nil
}

// computeWorkspaceStatusFileRoot returns a file root containing either
// stable-status.txt or volatile-status.txt, based on the contents
// provided by the client through the WorkspaceStatus function.
func (*baseComputer[TReference, TMetadata]) computeWorkspaceStatusFileRoot(
	ctx context.Context,
	e FileRootEnvironment[TReference, TMetadata],
	f model_core.Message[model_starlark_pb.FileView, TReference],
	fileLabel label.CanonicalLabel,
	directoryLayout model_analysis_pb.DirectoryLayout,
) (PatchedFileRootValue[TMetadata], error) {
	workspaceStatus := e.GetWorkspaceStatusValue(&model_analysis_pb.WorkspaceStatus_KeyBuilder{})
	directoryCreationParameters, gotDirectoryCreationParameters := e.GetDirectoryCreationParametersObject(&model_analysis_pb.DirectoryCreationParameters_KeyBuilder{})
	fileCreationParameters, gotFileCreationParameters := e.GetFileCreationParametersObject(&model_analysis_pb.FileCreationParameters_KeyBuilder{})
	if !workspaceStatus.IsSet() || !gotDirectoryCreationParameters || !gotFileCreationParameters {
		return PatchedFileRootValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	contents := workspaceStatus.Message.GetStableStatus()
	if fileLabel == volatileWorkspaceStatusFileLabel {
		contents = workspaceStatus.Message.GetVolatileStatus()
	}
	outputFileContents, err := model_filesystem.CreateFileMerkleTree(
		ctx,
		fileCreationParameters,
		cdc.NewBytesPeeker([]byte(contents)),
		model_filesystem.NewSimpleFileMerkleTreeCapturer(e),
	)
	if err != nil {
		return PatchedFileRootValue[TMetadata]{}, err
	}

	variant := model_core.Nested(f, f.Message.GetOwner().GetVariant())
	components, err := getPackageOutputDirectoryComponents(
		model_core.Nested(variant, variant.Message.GetConfigurationReference()),
		fileLabel.GetCanonicalPackage(),
		directoryLayout,
	)
	if err != nil {
		return PatchedFileRootValue[TMetadata]{}, err
	}

	var createdDirectory model_filesystem.CreatedDirectory[TMetadata]
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		return model_filesystem.CreateDirectoryMerkleTree(
			groupCtx,
			semaphore.NewWeighted(1),
			group,
			directoryCreationParameters,
			&singleFileDirectory[TMetadata, TMetadata]{
				components:   append(components, fileLabel.GetTargetName().ToComponents()...),
				isExecutable: false,
				file:         model_filesystem.NewSimpleCapturableFile(outputFileContents),
			},
			model_filesystem.NewSimpleDirectoryMerkleTreeCapturer(e),
			&createdDirectory,
		)
	})
	if err := group.Wait(); err != nil {
		return PatchedFileRootValue[TMetadata]{}, err
	}

	patcher := model_core.NewReferencePatcher[TMetadata]()
	value := &model_analysis_pb.FileRoot_ValueBuilder{}
	model_filesystem.SetCreatedDirectoryEntries(&createdDirectory, patcher, value.SetRootDirectory)
	return model_core.NewPatchedMessage(value, patcher), nil
}
