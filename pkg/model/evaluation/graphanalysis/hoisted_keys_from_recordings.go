package graphanalysis

import (
	"context"
	"fmt"

	model_core "bonanza.build/pkg/model/core"
	model_graphanalysis_pb "bonanza.build/pkg/proto/model/evaluation/graphanalysis"
)

func (c *baseComputer[TReference, TMetadata]) ComputeHoistedKeysFromRecordingsValue(ctx context.Context, key model_core.Message[model_graphanalysis_pb.HoistedKeysFromRecordings_KeyView, TReference], e HoistedKeysFromRecordingsEnvironment[TReference, TMetadata]) (PatchedHoistedKeysFromRecordingsValue[TMetadata], error) {
	encoder, err := c.binaryEncoderFactory.NewDeterministicBinaryEncoder(
		key.Message.GetEvaluationEncoders(),
		uint32(c.referenceFormat.GetMaximumObjectSizeBytes()),
	)
	if err != nil {
		return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("invalid evaluation encoders: %w", err)
	}

	// Read recordings one at a time. As the trainer only retains the
	// last one, the amount of memory needed does not depend on the
	// number of recordings.
	recordingReader := NewRecordingReader(c.parsedObjectPoolIngester, encoder)
	trainer := NewHoistedKeysTrainer(key.Message.GetKeyReferenceType())
	for i, recordingReferenceMessage := range key.Message.GetRecordingReferences().All() {
		recordingReference, err := model_core.FlattenDecodableReference(model_core.Nested(key, recordingReferenceMessage))
		if err != nil {
			return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("invalid recording reference at index %d: %w", i, err)
		}
		outcomes, err := recordingReader.ReadOutcomes(ctx, recordingReference)
		if err != nil {
			return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("failed to read recording at index %d: %w", i, err)
		}
		if err := trainer.Observe(outcomes); err != nil {
			return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("failed to process recording at index %d: %w", i, err)
		}
	}

	hoistedKeys, err := trainer.GetHoistedKeys(ctx, int(key.Message.GetMaximumHoistedKeysCount()))
	if err != nil {
		return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("failed to determine which keys to hoist: %w", err)
	}
	return model_core.NewSimplePatchedMessage[TMetadata](
		(&model_graphanalysis_pb.HoistedKeysFromRecordings_ValueBuilder{}).
			SetHoistedKeys(hoistedKeys.ToBuilder().Build()),
	), nil
}
