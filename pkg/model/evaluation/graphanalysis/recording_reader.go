package graphanalysis

import (
	"context"

	model_core "bonanza.build/pkg/model/core"
	model_encoding "bonanza.build/pkg/model/encoding"
	model_parser "bonanza.build/pkg/model/parser"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_graphanalysis_pb "bonanza.build/pkg/proto/model/evaluation/graphanalysis"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
)

// RecordingReader is capable of reading recordings that are stored in
// objects of their own, such as the ones yielded by
// RecordingFromEvaluations.
type RecordingReader[TReference object.BasicReference] struct {
	recordingReader model_parser.MessageObjectReader[TReference, model_graphanalysis_pb.RecordingView]
	keysReader      RecordedKeysReader[TReference]
}

// NewRecordingReader creates a RecordingReader. The encoder must be
// identical to the one that was used to create the recordings.
func NewRecordingReader[TReference object.BasicReference](parsedObjectPoolIngester *model_parser.ParsedObjectPoolIngester[TReference], encoder model_encoding.DeterministicBinaryEncoder) *RecordingReader[TReference] {
	encodedObjectParser := model_parser.NewEncodedObjectParser[TReference](encoder)
	return &RecordingReader[TReference]{
		recordingReader: newMessageObjectReader[TReference, model_graphanalysis_pb.RecordingView](parsedObjectPoolIngester, encodedObjectParser),
		keysReader:      newMessageObjectReader[TReference, list_pb.ListView[model_graphanalysis_pb.RecordedKeysView]](parsedObjectPoolIngester, encodedObjectParser),
	}
}

// ReadOutcomes reads a recording, and converts it back to the outcomes
// from which it was created.
func (r *RecordingReader[TReference]) ReadOutcomes(ctx context.Context, recordingReference model_core.Decodable[TReference]) (*Outcomes, error) {
	recording, err := r.recordingReader.ReadObject(ctx, recordingReference)
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to read recording")
	}
	return NewOutcomesFromRecording(ctx, r.keysReader, recording)
}
