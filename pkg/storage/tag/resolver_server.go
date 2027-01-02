package tag

import (
	"context"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/operationstream"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type resolverServer[TSignedValue AnySignedValue[TSignedValue]] struct {
	resolver                      Resolver[object.Namespace, TSignedValue]
	processLeaseValidationContext func(leaseValidationContext *object_pb.LeaseValidationContext) error
	slots                         *semaphore.Weighted
}

// NewStorageShardResolverServer creates a gRPC server that is capable
// of resolving tags to an object, for use by storage shards. Messages
// containing operations are required to contain a lease validation
// context, which is processed by clusterWatermark.
//
// Storage frontends don't validate the signatures of the tags returned
// by storage shards. The resolver must therefore only return tags whose
// signature has been validated.
//
// Every operation received through ResolveTags() holds a unit of slots
// from the moment it is received, until its result has been sent. The
// semaphore is shared by all streams.
func NewStorageShardResolverServer(resolver Resolver[object.Namespace, SignedValue], clusterWatermark *object.Watermark, slots *semaphore.Weighted) tag_pb.ResolverServer {
	return &resolverServer[SignedValue]{
		resolver: resolver,
		processLeaseValidationContext: func(leaseValidationContext *object_pb.LeaseValidationContext) error {
			if err := clusterWatermark.ProcessLeaseValidationContext(leaseValidationContext); err != nil {
				return util.StatusWrap(err, "Invalid lease validation context")
			}
			return nil
		},
		slots: slots,
	}
}

// NewStorageFrontendResolverServer creates a gRPC server that is capable
// of resolving tags to an object, for use by storage frontends. The
// signatures of the tags it returns are validated by clients.
//
// Operations of messages containing a lease validation context fail.
// Such messages indicate that the storage frontend is misconfigured to
// forward operations to another storage frontend, instead of storage
// shards.
//
// Every operation received through ResolveTags() holds a unit of slots
// from the moment it is received, until its result has been sent. The
// semaphore is shared by all streams.
func NewStorageFrontendResolverServer(resolver Resolver[object.Namespace, UnvalidatedSignedValue], slots *semaphore.Weighted) tag_pb.ResolverServer {
	return &resolverServer[UnvalidatedSignedValue]{
		resolver: resolver,
		processLeaseValidationContext: func(leaseValidationContext *object_pb.LeaseValidationContext) error {
			if leaseValidationContext != nil {
				return status.Error(codes.InvalidArgument, "This server is not a storage shard, and does not accept lease validation contexts")
			}
			return nil
		},
		slots: slots,
	}
}

func (s *resolverServer[TSignedValue]) ResolveTags(stream grpc.BidiStreamingServer[tag_pb.ResolveTagsRequest, tag_pb.ResolveTagsResponse]) error {
	return operationstream.Serve(
		stream,
		s.slots,
		func(request *tag_pb.ResolveTagsRequest) (operationstream.Operations[*tag_pb.ResolveTagsRequest, *tag_pb.ResolveTagsRequest_Operation, *tag_pb.ResolveTagsResponse_Result], error) {
			handshake := request.GetHandshake()
			if handshake == nil {
				return nil, status.Error(codes.InvalidArgument, "Initial message from client did not contain a handshake")
			}
			namespace, err := object.NewNamespace(handshake.GetNamespace())
			if err != nil {
				return nil, util.StatusWrap(err, "Invalid namespace")
			}
			return &resolveTagsOperations[TSignedValue]{
				server:    s,
				namespace: namespace,
			}, nil
		},
		func(results []*tag_pb.ResolveTagsResponse_Result) *tag_pb.ResolveTagsResponse {
			return tag_pb.ResolveTagsResponse_builder{
				Results: results,
			}.Build()
		},
	)
}

// resolveTagsOperations performs the operations received through a
// single ResolveTags() stream.
type resolveTagsOperations[TSignedValue AnySignedValue[TSignedValue]] struct {
	server    *resolverServer[TSignedValue]
	namespace object.Namespace
}

func (o *resolveTagsOperations[TSignedValue]) Get(request *tag_pb.ResolveTagsRequest) ([]*tag_pb.ResolveTagsRequest_Operation, error, error) {
	performOperations := request.GetPerformOperations()
	if performOperations == nil {
		return nil, nil, status.Error(codes.InvalidArgument, "Client sent a message that does not contain operations")
	}
	if err := o.server.processLeaseValidationContext(performOperations.GetLeaseValidationContext()); err != nil {
		return performOperations.GetOperations(), err, nil
	}
	return performOperations.GetOperations(), nil, nil
}

func (o *resolveTagsOperations[TSignedValue]) Perform(ctx context.Context, operation *tag_pb.ResolveTagsRequest_Operation) (*tag_pb.ResolveTagsResponse_Result, error) {
	key, err := NewKeyFromProto(operation.GetKey())
	if err != nil {
		return nil, err
	}

	var minimumTimestamp *time.Time
	if ts := operation.GetMinimumTimestamp(); ts != nil {
		if err := ts.CheckValid(); err != nil {
			return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid minimum timestamp")
		}
		v := ts.AsTime()
		minimumTimestamp = &v
	}

	ctx, cancel, err := withOperationTimeout(ctx, operation.GetTimeout())
	if err != nil {
		return nil, err
	}
	defer cancel()

	signedValue, complete, err := o.server.resolver.ResolveTag(ctx, o.namespace, key, minimumTimestamp)
	if err != nil {
		return nil, err
	}
	return tag_pb.ResolveTagsResponse_Result_builder{
		Resolved: tag_pb.ResolveTagsResponse_Result_Resolved_builder{
			SignedValue: signedValue.ToProto(),
			Complete:    complete,
		}.Build(),
	}.Build(), nil
}

func (resolveTagsOperations[TSignedValue]) NewErrorResult(err *status.Status) *tag_pb.ResolveTagsResponse_Result {
	return tag_pb.ResolveTagsResponse_Result_builder{
		Error: err.Proto(),
	}.Build()
}

func (o *resolveTagsOperations[TSignedValue]) GetMaximumMessageSizeBytes() int {
	return o.namespace.ReferenceFormat.GetMaximumObjectSizeBytes()
}
