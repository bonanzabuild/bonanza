package analysis_test

import (
	"context"
	"testing"
	"time"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_command_pb "bonanza.build/pkg/proto/model/command"
	model_encoding_pb "bonanza.build/pkg/proto/model/encoding"

	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"go.uber.org/mock/gomock"
)

func TestCompareRawActionResultOutcomes(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)
	bct := newBaseComputerTester(ctrl)

	actionEncodersValue := newBuilderView[model_analysis_pb.ActionEncoders_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ActionEncoders_ValueBuilder {
		return (&model_analysis_pb.ActionEncoders_ValueBuilder{}).
			SetActionEncoders(protorecord.BuildRepeatedMessage[model_encoding_pb.BinaryEncoderView]())
	})
	actionEncoders, err := bct.computer.ComputeActionEncodersObject(actionEncodersValue)
	require.NoError(t, err)

	newOutputs := func(name string) model_core.Decodable[model_core.CreatedObject[model_core.CreatedObjectTree]] {
		return newObject(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.PayloadBuilder {
			return (&model_command_pb.OutputsBuilder{}).
				SetLogs(protorecord.BuildRepeatedMessage(
					(&model_command_pb.LogBuilder{}).SetName(name).Build(),
				))
		})
	}
	outputs := newOutputs("stdout")

	// newValue creates a RawActionResult value referring to a
	// Result returned by a worker. The worker ID, resource usage and
	// log timings record how the outcome was obtained.
	newValue := func(exitCode int64, outputs model_core.Decodable[model_core.CreatedObject[model_core.CreatedObjectTree]], code codes.Code, worker string, duration time.Duration) model_core.Message[model_analysis_pb.RawActionResult_ValueView, model_core.CreatedObjectTree] {
		result := newObject(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.PayloadBuilder {
			result := (&model_command_pb.ResultBuilder{}).
				SetExitCode(exitCode).
				SetOutputsReference(attachObject(patcher, outputs).Build()).
				SetWorkerId(protorecord.BuildRepeatedMessage(
					(&model_command_pb.WorkerIdPropertyBuilder{}).
						SetKey("thread").
						SetValue(worker).
						Build(),
				)).
				SetLogTimings(protorecord.BuildRepeatedMessage(
					(&model_command_pb.LogTimingBuilder{}).
						SetTotalDelay(wellknown.NewDurationBuilderFromProto(durationpb.New(duration)).Build()).
						Build(),
				))
			if code != codes.OK {
				result.SetStatus(wellknown.NewStatusBuilderFromProto(status.New(code, "Failed on worker "+worker).Proto()).Build())
			}
			return result
		})
		return newBuilderView[model_analysis_pb.RawActionResult_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.RawActionResult_ValueBuilder {
			return (&model_analysis_pb.RawActionResult_ValueBuilder{}).SetResultReference(attachObject(patcher, result).Build())
		})
	}

	compare := func(a, b model_core.Message[model_analysis_pb.RawActionResult_ValueView, model_core.CreatedObjectTree]) bool {
		e := NewMockRawActionResultEnvironmentForTesting(ctrl)
		e.EXPECT().GetActionEncodersObject(eqKey(&model_analysis_pb.ActionEncoders_KeyBuilder{})).
			Return(actionEncoders, true).AnyTimes()
		sameOutcome, err := bct.computer.CompareRawActionResultOutcomes(ctx, model_core.Message[model_analysis_pb.RawActionResult_KeyView, model_core.CreatedObjectTree]{}, a, b, e)
		require.NoError(t, err)
		return sameOutcome
	}

	value := newValue(0, outputs, codes.OK, "1", time.Second)

	t.Run("DifferentProvenance", func(t *testing.T) {
		// Results that were obtained by different workers, but
		// have the same status, exit code and outputs, describe
		// the same outcome. Their values differ, as they record
		// which worker produced them.
		other := newValue(0, outputs, codes.OK, "2", 2*time.Second)
		require.NotEqual(t, value.OutgoingReferences.GetOutgoingReference(0).GetLocalReference(), other.OutgoingReferences.GetOutgoingReference(0).GetLocalReference())
		require.True(t, compare(value, other))
	})

	t.Run("DifferentExitCode", func(t *testing.T) {
		require.False(t, compare(value, newValue(1, outputs, codes.OK, "1", time.Second)))
	})

	t.Run("DifferentStatus", func(t *testing.T) {
		require.False(t, compare(value, newValue(0, outputs, codes.DeadlineExceeded, "1", time.Second)))
	})

	t.Run("DifferentStatusMessage", func(t *testing.T) {
		// Only the status code is part of the outcome.
		failed := newValue(0, outputs, codes.DeadlineExceeded, "1", time.Second)
		require.True(t, compare(failed, newValue(0, outputs, codes.DeadlineExceeded, "2", time.Second)))
	})

	t.Run("DifferentOutputs", func(t *testing.T) {
		require.False(t, compare(value, newValue(0, newOutputs("stderr"), codes.OK, "1", time.Second)))
	})
}

var _ model_analysis.RawActionResultEnvironmentForTesting = (*MockRawActionResultEnvironmentForTesting)(nil)
