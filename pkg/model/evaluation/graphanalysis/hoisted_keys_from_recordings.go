package graphanalysis

import (
	"context"
	"fmt"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_evaluation "bonanza.build/pkg/model/evaluation"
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

	// Replay every recording prior to letting the trainer observe it,
	// so that the results show how well it is able to predict changes
	// that it has not seen. This is skipped for the first two
	// recordings, as at least two are needed for training.
	//
	// Read recordings one at a time. As the trainer only retains the
	// last one, the amount of memory needed does not depend on the
	// number of recordings.
	recordingReader := NewRecordingReader(c.parsedObjectPoolIngester, encoder)
	lookupKeys, err := model_evaluation.NewHoistedKeysFromView(key.Message.GetLookupKeys())
	if err != nil {
		return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("invalid lookup keys: %w", err)
	}
	trainer := NewHoistedKeysTrainer(key.Message.GetKeyReferenceType(), &CachePolicy{
		MinimumCachedGraphletHeight: key.Message.GetMinimumCachedGraphletHeight(),
		LookupKeys:                  lookupKeys,
	})
	maximumHoistedKeysCount := int(key.Message.GetMaximumHoistedKeysCount())
	var replays []protorecord.Built[model_graphanalysis_pb.HoistedKeysFromRecordings_ReplayView]
	for i, recordingReferenceMessage := range key.Message.GetRecordingReferences().All() {
		recordingReference, err := model_core.FlattenDecodableReference(model_core.Nested(key, recordingReferenceMessage))
		if err != nil {
			return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("invalid recording reference at index %d: %w", i, err)
		}
		outcomes, err := recordingReader.ReadOutcomes(ctx, recordingReference)
		if err != nil {
			return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("failed to read recording at index %d: %w", i, err)
		}
		if i >= 2 {
			replay, err := trainer.Replay(ctx, outcomes, maximumHoistedKeysCount)
			if err != nil {
				return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("failed to replay recording at index %d: %w", i, err)
			}
			replays = append(
				replays,
				(&model_graphanalysis_pb.HoistedKeysFromRecordings_ReplayBuilder{}).
					SetLookupsCount(uint32(replay.LookupsCount)).
					SetUnchangedLookupsCount(uint32(replay.UnchangedLookupsCount)).
					SetMinimumLookupsCount(uint32(replay.MinimumLookupsCount)).
					SetValuesWrittenCount(uint32(replay.ValuesWrittenCount)).
					SetGraphletsWrittenCount(uint32(replay.GraphletsWrittenCount)).
					Build(),
			)
		}
		if err := trainer.Observe(outcomes); err != nil {
			return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("failed to process recording at index %d: %w", i, err)
		}
	}

	hoistedKeys, err := trainer.GetHoistedKeys(ctx, maximumHoistedKeysCount)
	if err != nil {
		return PatchedHoistedKeysFromRecordingsValue[TMetadata]{}, fmt.Errorf("failed to determine which keys to hoist: %w", err)
	}
	return model_core.NewSimplePatchedMessage[TMetadata](
		(&model_graphanalysis_pb.HoistedKeysFromRecordings_ValueBuilder{}).
			SetHoistedKeys(hoistedKeys.ToBuilder().Build()).
			SetReplays(protorecord.BuildRepeatedMessage(replays...)),
	), nil
}
