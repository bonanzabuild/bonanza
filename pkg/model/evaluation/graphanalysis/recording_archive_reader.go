package graphanalysis

import (
	"context"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_encoding "bonanza.build/pkg/model/encoding"
	model_parser "bonanza.build/pkg/model/parser"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_graphanalysis_pb "bonanza.build/pkg/proto/model/evaluation/graphanalysis"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/object/bar"

	"github.com/buildbarn/bb-storage/pkg/eviction"
	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RecordingArchiveReader provides access to recordings that are stored
// in a Bonanza Archive (BAR) that was created using
// RecordingArchiveWriter.
type RecordingArchiveReader struct {
	recordingReader *RecordingReader[object.LocalReference]
	entries         []recordingArchiveEntry
}

// NewRecordingArchiveReader reads the manifest of an archive. The
// encoder must be identical to the one that was used to create the
// archive.
func NewRecordingArchiveReader(ctx context.Context, archive *bar.Reader, encoder model_encoding.DeterministicBinaryEncoder) (*RecordingArchiveReader, error) {
	contents, err := archive.DownloadObject(ctx, archive.GetRootReference())
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to read manifest")
	}
	degree := contents.GetDegree()
	topLevelAny, err := protorecord.Parse[model_core_pb.TopLevelAnyView](contents.GetPayload(), degree)
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Failed to parse top-level message")
	}
	if typeName := topLevelAny.GetType().String(); typeName != recordingArchiveManifestMessageTypeName {
		return nil, status.Errorf(codes.InvalidArgument, "Root object contains a message of type %#v, while %#v was expected", typeName, recordingArchiveManifestMessageTypeName)
	}
	manifest, err := protorecord.Parse[model_graphanalysis_pb.RecordingArchiveManifestView](topLevelAny.GetValue(), degree)
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Failed to parse manifest")
	}
	var entries []recordingArchiveEntry
	for i, entry := range manifest.GetEntries().All() {
		recordingReference, err := model_core.FlattenDecodableReference(
			model_core.NewMessage[model_core_pb.DecodableReferenceView, object.LocalReference](entry.GetRecordingReference(), contents),
		)
		if err != nil {
			return nil, util.StatusWrapf(err, "Invalid recording reference of entry at index %d", i)
		}
		entries = append(entries, recordingArchiveEntry{
			name:               entry.GetName(),
			recordingReference: recordingReference,
		})
	}

	parsedObjectPoolIngester := model_parser.NewParsedObjectPoolIngester[object.LocalReference](
		model_parser.NewParsedObjectPool(
			eviction.NewLRUSet[model_parser.ParsedObjectEvictionKey](),
			/* maximumCount = */ 1e4,
			/* maximumSizeBytes = */ 1e8,
		),
		model_parser.NewDownloadingObjectReader[object.LocalReference](archive),
	)
	return &RecordingArchiveReader{
		recordingReader: NewRecordingReader(parsedObjectPoolIngester, encoder),
		entries:         entries,
	}, nil
}

// GetNames returns the names of all recordings contained in the archive,
// in the order in which the evaluations were performed.
func (r *RecordingArchiveReader) GetNames() []string {
	names := make([]string, 0, len(r.entries))
	for _, entry := range r.entries {
		names = append(names, entry.name)
	}
	return names
}

// GetRecordingReferences returns the references of all recordings
// contained in the archive, in the same order as GetNames(). The objects
// that are referenced can be obtained from the archive.
func (r *RecordingArchiveReader) GetRecordingReferences() []model_core.Decodable[object.LocalReference] {
	references := make([]model_core.Decodable[object.LocalReference], 0, len(r.entries))
	for _, entry := range r.entries {
		references = append(references, entry.recordingReference)
	}
	return references
}

// ReadOutcomes reads the recording at a given index in the list returned
// by GetNames().
func (r *RecordingArchiveReader) ReadOutcomes(ctx context.Context, index int) (*Outcomes, error) {
	return r.recordingReader.ReadOutcomes(ctx, r.entries[index].recordingReference)
}
