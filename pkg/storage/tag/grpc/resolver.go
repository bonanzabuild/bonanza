package grpc

import (
	"context"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/operationstream"
	"bonanza.build/pkg/storage/tag"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type resolver[TSignedValue any] struct {
	leaseValidationContextSource object.LeaseValidationContextSource
	client                       *operationstream.Client[object.Namespace, tag_pb.ResolveTagsRequest, tag_pb.ResolveTagsResponse, *tag_pb.ResolveTagsRequest_Operation, *tag_pb.ResolveTagsResponse_Result]
	newSignedValue               func(m *tag_pb.SignedValue, referenceFormat object.ReferenceFormat, key tag.Key) (TSignedValue, error)
}

// NewResolver creates a tag resolver that forwards all requests to
// resolve tags to a storage frontend using gRPC. All operations of a
// given namespace are sent over a single ResolveTags() stream, which is
// created when needed. The signatures of the tags that are returned are
// validated.
func NewResolver(client tag_pb.ResolverClient) tag.Resolver[object.Namespace, tag.SignedValue] {
	return &resolver[tag.SignedValue]{
		client:         operationstream.NewClient(resolveTagsProtocol{client: client}),
		newSignedValue: tag.NewSignedValueFromProto,
	}
}

// NewStorageShardResolver creates a tag resolver that forwards all
// requests to resolve tags to a storage shard using gRPC. This is used
// by storage frontends. All operations of a given namespace are sent
// over a single ResolveTags() stream, which is created when needed.
//
// Lease validation contexts obtained from leaseValidationContextSource
// are attached to all requests. These allow storage shards to validate
// leases of objects against the watermark of the cluster they are part
// of. As storage shards only return tags whose signature they validated,
// the signatures of the tags they return are not validated again.
func NewStorageShardResolver(client tag_pb.ResolverClient, leaseValidationContextSource object.LeaseValidationContextSource) tag.Resolver[object.Namespace, tag.UnvalidatedSignedValue] {
	return &resolver[tag.UnvalidatedSignedValue]{
		leaseValidationContextSource: leaseValidationContextSource,
		client:                       operationstream.NewClient(resolveTagsProtocol{client: client}),
		newSignedValue: func(m *tag_pb.SignedValue, referenceFormat object.ReferenceFormat, key tag.Key) (tag.UnvalidatedSignedValue, error) {
			return tag.NewUnvalidatedSignedValueFromProto(m, referenceFormat)
		},
	}
}

func (d *resolver[TSignedValue]) ResolveTag(ctx context.Context, namespace object.Namespace, key tag.Key, minimumTimestamp *time.Time) (TSignedValue, bool, error) {
	keyMessage, err := key.ToProto()
	if err != nil {
		var badSignedValue TSignedValue
		return badSignedValue, false, util.StatusWrap(err, "Failed to marshal key")
	}
	var minimumTimestampMessage *timestamppb.Timestamp
	if minimumTimestamp != nil {
		minimumTimestampMessage = timestamppb.New(*minimumTimestamp)
	}

	// The timeout is computed for every attempt, so that it
	// accounts for the time spent on previous attempts.
	result, err := object.CallWithLeaseValidationContext(
		ctx,
		d.leaseValidationContextSource,
		func(leaseValidationContext *object_pb.LeaseValidationContext) (*tag_pb.ResolveTagsResponse_Result, error) {
			return d.client.PerformOperation(ctx, namespace, leaseValidationContext, tag_pb.ResolveTagsRequest_Operation_builder{
				Key:              keyMessage,
				MinimumTimestamp: minimumTimestampMessage,
				Timeout:          getOperationTimeout(ctx),
			}.Build())
		},
	)
	if err != nil {
		var badSignedValue TSignedValue
		return badSignedValue, false, err
	}
	resolved := result.GetResolved()
	if resolved == nil {
		var badSignedValue TSignedValue
		return badSignedValue, false, status.Error(codes.Internal, "Server returned a result of an unknown type")
	}

	signedValue, err := d.newSignedValue(resolved.GetSignedValue(), namespace.ReferenceFormat, key)
	if err != nil {
		var badSignedValue TSignedValue
		return badSignedValue, false, util.StatusWrapWithCode(err, codes.Internal, "Received invalid signed value from server")
	}
	return signedValue, resolved.GetComplete(), nil
}

// resolveTagsProtocol describes the messages of ResolveTags() streams.
type resolveTagsProtocol struct {
	client tag_pb.ResolverClient
}

func (p resolveTagsProtocol) OpenStream(ctx context.Context) (grpc.BidiStreamingClient[tag_pb.ResolveTagsRequest, tag_pb.ResolveTagsResponse], error) {
	return p.client.ResolveTags(ctx)
}

func (resolveTagsProtocol) NewHandshake(namespace object.Namespace) *tag_pb.ResolveTagsRequest {
	return tag_pb.ResolveTagsRequest_builder{
		Handshake: tag_pb.ResolveTagsRequest_Handshake_builder{
			Namespace: namespace.ToProto(),
		}.Build(),
	}.Build()
}

func (resolveTagsProtocol) NewPerformOperationsRequest(leaseValidationContext *object_pb.LeaseValidationContext, operations []*tag_pb.ResolveTagsRequest_Operation) *tag_pb.ResolveTagsRequest {
	return tag_pb.ResolveTagsRequest_builder{
		PerformOperations: tag_pb.ResolveTagsRequest_PerformOperations_builder{
			LeaseValidationContext: leaseValidationContext,
			Operations:             operations,
		}.Build(),
	}.Build()
}

func (resolveTagsProtocol) GetResults(response *tag_pb.ResolveTagsResponse) []*tag_pb.ResolveTagsResponse_Result {
	return response.GetResults()
}

func (resolveTagsProtocol) GetMaximumMessageSizeBytes(namespace object.Namespace) int {
	return namespace.ReferenceFormat.GetMaximumObjectSizeBytes()
}
