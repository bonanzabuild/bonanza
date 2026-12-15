package analysis_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	"bonanza.build/pkg/encoding/utf8stat"
	model_core "bonanza.build/pkg/model/core"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestWorkspaceStatusFileRoot(t *testing.T) {
	const (
		stableStatus   = "BUILD_EMBED_LABEL release\nBUILD_HOST host\nBUILD_USER user\nSTABLE_SCM_REVISION abc\n"
		volatileStatus = "BUILD_TIMESTAMP 12345\nFORMATTED_DATE 1970 Jan 01 00 00 00 Thu\n"
	)

	for _, tc := range []struct {
		name     string
		label    string
		contents string
		path     []string
	}{
		{
			name:     "Stable",
			label:    "@@builtins_core+//:stable-status.txt",
			contents: stableStatus,
			path:     []string{"bazel-out", "none", "bin", "external", "builtins_core+", "stable-status.txt"},
		},
		{
			name:     "Volatile",
			label:    "@@builtins_core+//:volatile-status.txt",
			contents: volatileStatus,
			path:     []string{"bazel-out", "none", "bin", "external", "builtins_core+", "volatile-status.txt"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl, ctx := gomock.WithContext(t.Context(), t)
			bct := newBaseComputerTester(ctrl)
			e := NewMockFileRootEnvironmentForTesting(ctrl)
			bct.expectGetDirectoryCreationParametersObject(t, e)
			bct.expectGetFileCreationParametersObject(t, e)
			bct.expectCaptureCreatedObject(e).AnyTimes()
			bct.expectCaptureExistingObject(e).AnyTimes()
			e.EXPECT().GetWorkspaceStatusValue(
				eqKey(&model_analysis_pb.WorkspaceStatus_KeyBuilder{}),
			).Return(testMessageBuilderView[model_analysis_pb.WorkspaceStatus_ValueView](
				model_core.NewSimpleMessage[model_core.CreatedObjectTree](
					(&model_analysis_pb.WorkspaceStatus_ValueBuilder{}).
						SetStableStatus(stableStatus).
						SetVolatileStatus(volatileStatus).
						Build(),
				),
			))

			fileRoot, err := bct.computer.ComputeFileRootValue(
				ctx,
				testMessageBuilderView[model_analysis_pb.FileRoot_KeyView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
					(&model_analysis_pb.FileRoot_KeyBuilder{}).
						SetDirectoryLayout(model_analysis_pb.DirectoryLayout_INPUT_ROOT).
						SetFile((&model_starlark_pb.FileBuilder{}).
							SetLabel(tc.label).
							SetOwner((&model_starlark_pb.File_OwnerBuilder{}).
								SetTargetName("stamp").
								SetType(model_starlark_pb.File_Owner_FILE).Build()).Build()),
				)),
				e,
			)
			require.NoError(t, err)

			requireEqualPatchedBuilders(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.FileRoot_ValueBuilder {
				leaves := newTestDirectory(&testLeaves{
					Files: []*testFileNode{
						{
							Name: tc.path[len(tc.path)-1],
							Properties: (&model_filesystem_pb.FilePropertiesBuilder{}).
								SetContents((&model_filesystem_pb.FileContentsBuilder{}).SetLeaf((&model_filesystem_pb.FilePartBuilder{}).SetChunkReference(attachObject(patcher, newObject(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.PayloadBuilder {
									return (&wellknown.BytesValueBuilder{}).SetValue([]byte(tc.contents))
								})).Build()).SetStats((&model_filesystem_pb.FileContentsStatsBuilder{}).SetTotalSizeBytes(uint64(len(tc.contents))).SetUtf8Stat(uint64(utf8stat.Compute([]byte(tc.contents)))).Build()).Build()).Build()),
						},
					},
				})
				contents := leaves
				for i := len(tc.path) - 2; i >= 0; i-- {
					contents = singleChildDirectoryContents(tc.path[i], contents)
				}
				return setTestMessages(&model_analysis_pb.FileRoot_ValueBuilder{}, contents, (*model_analysis_pb.FileRoot_ValueBuilder).SetRootDirectory)
			}, fileRoot)
			fileRoot.Discard()
		})
	}
}
