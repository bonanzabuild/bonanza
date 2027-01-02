package tag

import (
	"context"

	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/operationstream"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type updaterServer struct {
	updater          Updater[object.Namespace, SignedValue, []byte]
	clusterWatermark *object.Watermark
	slots            *semaphore.Weighted
}

// NewUpdaterServer creates a gRPC server that is capable of creating or
// updating existing tags contained in the tag store. This is used by
// storage shards to accept updates from storage frontends.
//
// Messages containing operations are required to contain a lease
// validation context, which is processed by clusterWatermark. Every
// operation received through UpdateTags() holds a unit of slots from
// the moment it is received, until its result has been sent. The
// semaphore is shared by all streams.
func NewUpdaterServer(updater Updater[object.Namespace, SignedValue, []byte], clusterWatermark *object.Watermark, slots *semaphore.Weighted) tag_pb.UpdaterServer {
	return &updaterServer{
		updater:          updater,
		clusterWatermark: clusterWatermark,
		slots:            slots,
	}
}

func (s *updaterServer) UpdateTags(stream grpc.BidiStreamingServer[tag_pb.UpdateTagsRequest, tag_pb.UpdateTagsResponse]) error {
	return operationstream.Serve(
		stream,
		s.slots,
		func(request *tag_pb.UpdateTagsRequest) (operationstream.Operations[*tag_pb.UpdateTagsRequest, *tag_pb.UpdateTagsRequest_Operation, *tag_pb.UpdateTagsResponse_Result], error) {
			handshake := request.GetHandshake()
			if handshake == nil {
				return nil, status.Error(codes.InvalidArgument, "Initial message from client did not contain a handshake")
			}
			namespace, err := object.NewNamespace(handshake.GetNamespace())
			if err != nil {
				return nil, util.StatusWrap(err, "Invalid namespace")
			}
			return &updateTagsOperations{
				server:    s,
				namespace: namespace,
			}, nil
		},
		func(results []*tag_pb.UpdateTagsResponse_Result) *tag_pb.UpdateTagsResponse {
			return tag_pb.UpdateTagsResponse_builder{
				Results: results,
			}.Build()
		},
	)
}

// updateTagsOperations performs the operations received through a
// single UpdateTags() stream.
type updateTagsOperations struct {
	server    *updaterServer
	namespace object.Namespace
}

func (o *updateTagsOperations) Get(request *tag_pb.UpdateTagsRequest) ([]*tag_pb.UpdateTagsRequest_Operation, error, error) {
	performOperations := request.GetPerformOperations()
	if performOperations == nil {
		return nil, nil, status.Error(codes.InvalidArgument, "Client sent a message that does not contain operations")
	}
	if err := o.server.clusterWatermark.ProcessLeaseValidationContext(performOperations.GetLeaseValidationContext()); err != nil {
		return performOperations.GetOperations(), util.StatusWrap(err, "Invalid lease validation context"), nil
	}
	return performOperations.GetOperations(), nil, nil
}

func (o *updateTagsOperations) Perform(ctx context.Context, operation *tag_pb.UpdateTagsRequest_Operation) (*tag_pb.UpdateTagsResponse_Result, error) {
	key, err := NewKeyFromProto(operation.GetKey())
	if err != nil {
		return nil, util.StatusWrap(err, "Invalid key")
	}

	signedValue, err := NewSignedValueFromProto(operation.GetSignedValue(), o.namespace.ReferenceFormat, key)
	if err != nil {
		return nil, util.StatusWrap(err, "Invalid signed value")
	}

	ctx, cancel, err := withOperationTimeout(ctx, operation.GetTimeout())
	if err != nil {
		return nil, err
	}
	defer cancel()

	if err := o.server.updater.UpdateTag(ctx, o.namespace, key, signedValue, operation.GetLease()); err != nil {
		return nil, err
	}
	return tag_pb.UpdateTagsResponse_Result_builder{
		Updated: &emptypb.Empty{},
	}.Build(), nil
}

func (updateTagsOperations) NewErrorResult(err *status.Status) *tag_pb.UpdateTagsResponse_Result {
	return tag_pb.UpdateTagsResponse_Result_builder{
		Error: err.Proto(),
	}.Build()
}

func (o *updateTagsOperations) GetMaximumMessageSizeBytes() int {
	return o.namespace.ReferenceFormat.GetMaximumObjectSizeBytes()
}
