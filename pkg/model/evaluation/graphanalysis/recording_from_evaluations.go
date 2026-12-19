package graphanalysis

import (
	"context"
	"fmt"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	model_graphanalysis_pb "bonanza.build/pkg/proto/model/evaluation/graphanalysis"
)

func (c *baseComputer[TReference, TMetadata]) ComputeRecordingFromEvaluationsValue(ctx context.Context, key model_core.Message[model_graphanalysis_pb.RecordingFromEvaluations_KeyView, TReference], e RecordingFromEvaluationsEnvironment[TReference, TMetadata]) (PatchedRecordingFromEvaluationsValue[TMetadata], error) {
	// Outcomes of evaluations are encoded using the encoders that
	// were provided as part of their actions. Use the same encoders
	// for the recording, as it is just as confidential.
	encoder, err := c.binaryEncoderFactory.NewDeterministicBinaryEncoder(
		key.Message.GetEvaluationEncoders(),
		uint32(c.referenceFormat.GetMaximumObjectSizeBytes()),
	)
	if err != nil {
		return PatchedRecordingFromEvaluationsValue[TMetadata]{}, fmt.Errorf("invalid evaluation encoders: %w", err)
	}

	outcomesReference, err := model_core.FlattenDecodableReference(model_core.Nested(key, key.Message.GetOutcomesReference()))
	if err != nil {
		return PatchedRecordingFromEvaluationsValue[TMetadata]{}, fmt.Errorf("invalid outcomes reference: %w", err)
	}
	outcomes, err := NewOutcomesReaders(c.parsedObjectPoolIngester, encoder).ReadOutcomes(
		ctx,
		c.referenceFormat,
		model_core.Nested(key, key.Message.GetRequestedKeys()),
		outcomesReference,
	)
	if err != nil {
		return PatchedRecordingFromEvaluationsValue[TMetadata]{}, fmt.Errorf("failed to read outcomes: %w", err)
	}

	recording, err := NewRecording(
		ctx,
		outcomes,
		btree.Options[TMetadata]{
			Capturer:           e,
			Encoder:            encoder,
			ChunkingParameters: c.chunkingParameters,
		},
	)
	if err != nil {
		return PatchedRecordingFromEvaluationsValue[TMetadata]{}, fmt.Errorf("failed to create recording: %w", err)
	}
	createdRecording, err := model_core.MarshalAndEncodeDeterministic(recording, c.referenceFormat, encoder)
	if err != nil {
		return PatchedRecordingFromEvaluationsValue[TMetadata]{}, fmt.Errorf("failed to create recording object: %w", err)
	}
	return model_core.BuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) (*model_graphanalysis_pb.RecordingFromEvaluations_ValueBuilder, error) {
		recordingReference, err := patcher.CaptureAndAddDecodableReference(ctx, createdRecording, e)
		if err != nil {
			return nil, err
		}
		return (&model_graphanalysis_pb.RecordingFromEvaluations_ValueBuilder{}).
			SetRecordingReference(recordingReference.Build()), nil
	})
}
