package command

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_command_pb "bonanza.build/pkg/proto/model/command"

	"github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/protobuf/types/known/emptypb"
)

func TestNewRunnerStringTemplate(t *testing.T) {
	buildDirectoryAbsolutePath := &runner.StringTemplate_Part_BuildDirectoryAbsolutePath{
		BuildDirectoryAbsolutePath: &emptypb.Empty{},
	}

	t.Run("InputRootAbsolutePath", func(t *testing.T) {
		paths := runnerDirectivePaths{
			inputRootDirectory: "build/root",
			jobserverFIFO:      "build/jobserver/fifo",
		}
		runnerTemplate, err := newRunnerStringTemplate(
			protorecord.ToView((&model_command_pb.StringTemplateBuilder{}).
				SetPrefix("--root=").
				SetParts(protorecord.BuildRepeatedMessage((&model_command_pb.StringTemplate_PartBuilder{}).
					SetInputRootAbsolutePath((&wellknown.EmptyBuilder{}).Build()).
					SetSuffix("/bin").
					Build())).
				Build()),
			&paths,
		)
		require.NoError(t, err)
		testutil.RequireEqualProto(t, &runner.StringTemplate{
			Prefix: "--root=",
			Parts: []*runner.StringTemplate_Part{{
				Directive: buildDirectoryAbsolutePath,
				Suffix:    "/build/root/bin",
			}},
		}, runnerTemplate)
		require.False(t, paths.usesJobserver)
	})

	t.Run("JobserverFIFOAbsolutePath", func(t *testing.T) {
		// The directive should expand to a path in the build
		// directory, and cause a FIFO to be created there.
		paths := runnerDirectivePaths{
			inputRootDirectory: "build/root",
			jobserverFIFO:      "build/jobserver/fifo",
		}
		runnerTemplate, err := newRunnerStringTemplate(
			protorecord.ToView((&model_command_pb.StringTemplateBuilder{}).
				SetPrefix("--jobserver-auth=fifo:").
				SetParts(protorecord.BuildRepeatedMessage((&model_command_pb.StringTemplate_PartBuilder{}).
					SetJobserverFifoAbsolutePath((&wellknown.EmptyBuilder{}).Build()).
					Build())).
				Build()),
			&paths,
		)
		require.NoError(t, err)
		testutil.RequireEqualProto(t, &runner.StringTemplate{
			Prefix: "--jobserver-auth=fifo:",
			Parts: []*runner.StringTemplate_Part{{
				Directive: buildDirectoryAbsolutePath,
				Suffix:    "/build/jobserver/fifo",
			}},
		}, runnerTemplate)
		require.True(t, paths.usesJobserver)
	})
}
