package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/core/spill"
	model_encoding "bonanza.build/pkg/model/encoding"
	model_evaluation "bonanza.build/pkg/model/evaluation"
	model_parser "bonanza.build/pkg/model/parser"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"
	"bonanza.build/pkg/storage/object"
	object_namespacemapping "bonanza.build/pkg/storage/object/namespacemapping"
)

// evaluationsList is a list of evaluations, which is either stored at
// the top level of the outcomes of a build, or nested in a graphlet.
type evaluationsList = model_core.Message[protorecord.RepeatedMessage[model_evaluation_pb.EvaluationsView], object.LocalReference]

// evaluationsReader is capable of reading the outcomes of a build.
type evaluationsReader struct {
	evaluations model_parser.MessageObjectReader[object.LocalReference, list_pb.ListView[model_evaluation_pb.EvaluationsView]]
	graphlet    model_parser.MessageObjectReader[object.LocalReference, model_evaluation_pb.GraphletView]
	evaluation  model_parser.MessageObjectReader[object.LocalReference, model_evaluation_pb.EvaluationView]
	keys        model_parser.MessageObjectReader[object.LocalReference, list_pb.ListView[model_evaluation_pb.KeysView]]
}

func newEvaluationsMessageReader[TMessage model_core.ViewParser[TMessage]](
	parsedObjectPoolIngester *model_parser.ParsedObjectPoolIngester[object.LocalReference],
	binaryEncoder model_encoding.DeterministicBinaryEncoder,
) model_parser.MessageObjectReader[object.LocalReference, TMessage] {
	return model_parser.LookupParsedObjectReader(
		parsedObjectPoolIngester,
		model_parser.NewChainedObjectParser(
			model_parser.NewEncodedObjectParser[object.LocalReference](binaryEncoder),
			model_parser.NewProtoObjectParser[object.LocalReference, TMessage](),
		),
	)
}

// openEvaluationsList reads the top-level list of evaluations of a
// build. It attempts to decode the list using each of the recently
// observed encoders. The first encoder that succeeds is used for
// decoding all other objects as well. For future page views, it is moved
// to the front of the list stored in the cookie.
func (s *BrowserService) openEvaluationsList(ctx context.Context, reference model_core.Decodable[object.GlobalReference], cookie *browserCookie) (*evaluationsReader, evaluationsList, error) {
	parsedObjectPoolIngester := model_parser.NewParsedObjectPoolIngester(
		s.parsedObjectPool,
		model_parser.NewDownloadingObjectReader(
			object_namespacemapping.NewNamespaceAddingDownloader(s.objectDownloader, reference.Value.InstanceName),
		),
	)

	err := errors.New("no usable encoders")
	for i, recentlyObservedEncoder := range cookie.recentlyObservedEncoders {
		binaryEncoder, encoderErr := browserBinaryEncoderFactory.NewDeterministicBinaryEncoder(
			recentlyObservedEncoder.GetConfiguration(),
			uint32(reference.Value.GetReferenceFormat().GetMaximumObjectSizeBytes()),
		)
		if encoderErr != nil {
			err = fmt.Errorf("failed to create encoder: %w", encoderErr)
			continue
		}
		if !mayTryEncoder(i, binaryEncoder) {
			continue
		}
		evaluationsMessageReader := newEvaluationsMessageReader[list_pb.ListView[model_evaluation_pb.EvaluationsView]](parsedObjectPoolIngester, binaryEncoder)
		list, readErr := evaluationsMessageReader.ReadObject(
			ctx,
			model_core.CopyDecodable(reference, reference.Value.LocalReference),
		)
		if readErr != nil {
			err = fmt.Errorf("failed to download and decode evaluations list object: %w", readErr)
			continue
		}

		cookie.useEncoderAtIndex(i)
		return &evaluationsReader{
			evaluations: evaluationsMessageReader,
			graphlet:    newEvaluationsMessageReader[model_evaluation_pb.GraphletView](parsedObjectPoolIngester, binaryEncoder),
			evaluation:  newEvaluationsMessageReader[model_evaluation_pb.EvaluationView](parsedObjectPoolIngester, binaryEncoder),
			keys:        newEvaluationsMessageReader[list_pb.ListView[model_evaluation_pb.KeysView]](parsedObjectPoolIngester, binaryEncoder),
		}, model_core.Nested(list, list.Message.GetElements()), nil
	}
	return nil, evaluationsList{}, err
}

// findGraphlet looks up the graphlet of a key in a list of evaluations.
// If the key is not present, a message that is not set is returned.
func (er *evaluationsReader) findGraphlet(ctx context.Context, list evaluationsList, keyReference object.LocalReference) (model_core.Message[model_evaluation_pb.GraphletView, object.LocalReference], error) {
	var bad model_core.Message[model_evaluation_pb.GraphletView, object.LocalReference]
	evaluatedKey, err := btree.Find(
		ctx,
		er.evaluations,
		list,
		model_evaluation.EvaluationsSummarizer,
		func(leaf model_evaluation_pb.EvaluatedKeyView) int {
			return bytes.Compare(keyReference.GetRawReference(), leaf.GetKeyReference())
		},
		func(firstKey []byte) int {
			return bytes.Compare(keyReference.GetRawReference(), firstKey)
		},
	)
	if err != nil {
		return bad, fmt.Errorf("failed to look up key in evaluations list: %w", err)
	}
	if !evaluatedKey.IsSet() {
		return bad, nil
	}
	if !evaluatedKey.Message.IsSet() {
		return bad, errors.New("evaluations list entry is not a valid leaf")
	}
	graphlet := evaluatedKey.Message.GetGraphlet()
	if !graphlet.IsSet() {
		return bad, errors.New("evaluations list entry has no graphlet")
	}
	return model_core.Nested(evaluatedKey, graphlet), nil
}

// getNestedEvaluations returns the evaluations of dependencies that are
// stored in a graphlet.
func (er *evaluationsReader) getNestedEvaluations(ctx context.Context, graphlet model_core.Message[model_evaluation_pb.GraphletView, object.LocalReference]) (evaluationsList, error) {
	list, err := spill.GetList(ctx, er.graphlet, graphlet, model_evaluation_pb.GraphletView.GetDependencyEvaluations)
	if err != nil {
		return evaluationsList{}, fmt.Errorf("failed to obtain evaluations of dependencies: %w", err)
	}
	return list, nil
}
