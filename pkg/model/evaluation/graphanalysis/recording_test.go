package graphanalysis_test

import (
	"context"
	"sync"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/model/chunking"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	model_encoding "bonanza.build/pkg/model/encoding"
	"bonanza.build/pkg/model/evaluation/graphanalysis"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_encoding_pb "bonanza.build/pkg/proto/model/encoding"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"
	model_graphanalysis_pb "bonanza.build/pkg/proto/model/evaluation/graphanalysis"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type testMetadata struct{}

func (testMetadata) Discard() {}

// testEnvironment stores objects in memory.
type testEnvironment struct {
	lock    sync.Mutex
	objects map[object.LocalReference]*object.Contents
}

func newTestEnvironment() *testEnvironment {
	return &testEnvironment{
		objects: map[object.LocalReference]*object.Contents{},
	}
}

func (e *testEnvironment) CaptureCreatedObject(ctx context.Context, createdObject model_core.CreatedObject[model_core.ReferenceMetadata]) (model_core.ReferenceMetadata, error) {
	e.lock.Lock()
	e.objects[createdObject.Contents.GetLocalReference()] = createdObject.Contents
	e.lock.Unlock()
	return testMetadata{}, nil
}

// newTestOutcomes creates outcomes in which every key depends on the
// ones before it. The last key is the one that was requested.
func newTestOutcomes(count graphanalysis.Key) *graphanalysis.Outcomes {
	outcomes := &graphanalysis.Outcomes{
		KeyReferenceTypes: []model_evaluation_pb.KeyReferenceType{
			model_evaluation_pb.KeyReferenceType_KEY,
			model_evaluation_pb.KeyReferenceType_ERASED_KEY,
			model_evaluation_pb.KeyReferenceType_KEY_TYPE,
		},
		Keys: map[graphanalysis.Key]graphanalysis.Outcome{},
	}
	keyTypeReferences := [...]uint64{
		uint64(util.Must(graphanalysis.NewKeyTypeReference(protorecord.ToView((model_evaluation_pb.ProgressCounterView{}).Type()), object.SHA256V1ReferenceFormat))),
		uint64(util.Must(graphanalysis.NewKeyTypeReference(protorecord.ToView((list_pb.ListView[model_evaluation_pb.EvaluationsView]{}).Type()), object.SHA256V1ReferenceFormat))),
	}
	for key := graphanalysis.Key(1); key <= count; key++ {
		outcome := graphanalysis.Outcome{
			KeyReferences:  []uint64{uint64(key), uint64(key / 10), keyTypeReferences[key/10%2]},
			ValueReference: uint64(key%10) * 0x123456789,
		}
		for dependency := max(1, int(key)-3); dependency < int(key); dependency++ {
			outcome.Dependencies = append(outcome.Dependencies, graphanalysis.Key(dependency))
		}
		outcomes.Keys[key] = outcome
	}
	return outcomes
}

func TestNewOutcomesFromRecording(t *testing.T) {
	read := func(keyReferenceTypes []model_evaluation_pb.KeyReferenceType, keys ...*model_graphanalysis_pb.RecordedKeyBuilder) error {
		var nodes []protorecord.Built[model_graphanalysis_pb.RecordedKeysView]
		for _, key := range keys {
			nodes = append(nodes, (&model_graphanalysis_pb.RecordedKeysBuilder{}).SetLeaf(key.Build()).Build())
		}
		_, err := graphanalysis.NewOutcomesFromRecording[object.LocalReference](
			t.Context(),
			nil,
			model_core.NewSimpleMessage[object.LocalReference](protorecord.ToView(
				(&model_graphanalysis_pb.RecordingBuilder{}).
					SetKeyReferenceTypes(protorecord.BuildRepeatedInt(keyReferenceTypes...)).
					SetKeys(protorecord.BuildRepeatedMessage(nodes...)).
					Build(),
			)),
		)
		return err
	}

	keyReferenceTypes := []model_evaluation_pb.KeyReferenceType{
		model_evaluation_pb.KeyReferenceType_KEY,
		model_evaluation_pb.KeyReferenceType_KEY_TYPE,
	}
	require.NoError(t, read(keyReferenceTypes))
	require.NoError(t, read(
		keyReferenceTypes,
		(&model_graphanalysis_pb.RecordedKeyBuilder{}).SetKeyReferences(protorecord.BuildRepeatedInt[uint64](1, 2)),
	))
	testutil.RequireEqualStatus(
		t,
		status.Error(codes.InvalidArgument, "No key reference types are provided"),
		read(nil),
	)
	testutil.RequireEqualStatus(
		t,
		status.Error(codes.InvalidArgument, "Key 0000000000000001 is not higher than the one before it"),
		read(
			keyReferenceTypes,
			(&model_graphanalysis_pb.RecordedKeyBuilder{}).SetKeyReferences(protorecord.BuildRepeatedInt[uint64](1, 2)),
			(&model_graphanalysis_pb.RecordedKeyBuilder{}).SetKeyReferences(protorecord.BuildRepeatedInt[uint64](1, 3)),
		),
	)
	testutil.RequireEqualStatus(
		t,
		status.Error(codes.InvalidArgument, "Key has 0 references, while there are 2 key reference types"),
		read(
			keyReferenceTypes,
			(&model_graphanalysis_pb.RecordedKeyBuilder{}).SetValueReference(1),
		),
	)
	testutil.RequireEqualStatus(
		t,
		status.Error(codes.InvalidArgument, "Key has 3 references, while there are 2 key reference types"),
		read(
			keyReferenceTypes,
			(&model_graphanalysis_pb.RecordedKeyBuilder{}).SetKeyReferences(protorecord.BuildRepeatedInt[uint64](1, 4)),
			(&model_graphanalysis_pb.RecordedKeyBuilder{}).SetKeyReferences(protorecord.BuildRepeatedInt[uint64](2, 3, 4)),
		),
	)
}

func TestNewRecordingSharesObjects(t *testing.T) {
	// If a key is added or changed, most of the objects of the
	// recording should remain the same. This should even be the case
	// if the key that is added has a type that was not used before.
	encoder, err := model_encoding.NewBinaryEncoderFactory(true).NewDeterministicBinaryEncoder(
		protorecord.RepeatedMessage[model_encoding_pb.BinaryEncoderView]{},
		uint32(object.SHA256V1ReferenceFormat.GetMaximumObjectSizeBytes()),
	)
	require.NoError(t, err)
	e := newTestEnvironment()
	record := func(outcomes *graphanalysis.Outcomes) {
		recording, err := graphanalysis.NewRecording(
			t.Context(),
			outcomes,
			btree.Options[model_core.ReferenceMetadata]{
				Capturer:           e,
				Encoder:            encoder,
				ChunkingParameters: util.Must(chunking.NewParameters(1024, 8*1024, object.SHA256V1ReferenceFormat)),
			},
		)
		require.NoError(t, err)
		recording.Discard()
	}

	outcomes := newTestOutcomes(10000)
	record(outcomes)
	initialCount := len(e.objects)
	require.Greater(t, initialCount, 100)
	record(outcomes)
	require.Len(t, e.objects, initialCount)

	keyTypeReference := util.Must(graphanalysis.NewKeyTypeReference(protorecord.ToView((model_evaluation_pb.EvaluationView{}).Type()), object.SHA256V1ReferenceFormat))
	outcomes.Keys[0] = graphanalysis.Outcome{KeyReferences: []uint64{0, 0, uint64(keyTypeReference)}, ValueReference: 1}
	outcomes.Keys[5000] = graphanalysis.Outcome{KeyReferences: outcomes.Keys[5000].KeyReferences, ValueReference: 2}
	record(outcomes)
	require.Greater(t, len(e.objects), initialCount)
	require.Less(t, len(e.objects), initialCount+15)
}
