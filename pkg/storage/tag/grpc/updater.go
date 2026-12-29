package grpc

import (
	"context"

	object_pb "bonanza.build/pkg/proto/storage/object"
	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/operationstream"
	"bonanza.build/pkg/storage/tag"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type updater struct {
	leaseValidationContextSource object.LeaseValidationContextSource
	client                       *operationstream.Client[object.Namespace, tag_pb.UpdateTagsRequest, tag_pb.UpdateTagsResponse, *tag_pb.UpdateTagsRequest_Operation, *tag_pb.UpdateTagsResponse_Result]
}

// NewUpdater creates a tag updater that forwards all requests to update
// tags to a storage shard using gRPC. This is used by storage
// frontends. All operations of a given namespace are sent over a
// single UpdateTags() stream, which is created when needed. Storage
// shards validate the signatures of the tags.
//
// Lease validation contexts obtained from leaseValidationContextSource
// are attached to all requests. These allow storage shards to detect
// that leases of tags are invalid.
func NewUpdater(client tag_pb.UpdaterClient, leaseValidationContextSource object.LeaseValidationContextSource) tag.Updater[object.Namespace, tag.UnvalidatedSignedValue, []byte] {
	return &updater{
		leaseValidationContextSource: leaseValidationContextSource,
		client:                       operationstream.NewClient(updateTagsProtocol{client: client}),
	}
}

func (d *updater) UpdateTag(ctx context.Context, namespace object.Namespace, key tag.Key, value tag.UnvalidatedSignedValue, lease []byte) error {
	keyMessage, err := key.ToProto()
	if err != nil {
		return util.StatusWrap(err, "Failed to marshal key")
	}

	// The timeout is computed for every attempt, so that it
	// accounts for the time spent on previous attempts.
	signedValueMessage := value.ToProto()
	result, err := object.CallWithLeaseValidationContext(
		ctx,
		d.leaseValidationContextSource,
		func(leaseValidationContext *object_pb.LeaseValidationContext) (*tag_pb.UpdateTagsResponse_Result, error) {
			return d.client.PerformOperation(ctx, namespace, leaseValidationContext, tag_pb.UpdateTagsRequest_Operation_builder{
				Key:         keyMessage,
				SignedValue: signedValueMessage,
				Lease:       lease,
				Timeout:     getOperationTimeout(ctx),
			}.Build())
		},
	)
	if err != nil {
		return err
	}
	if result.GetUpdated() == nil {
		return status.Error(codes.Internal, "Server returned a result of an unknown type")
	}
	return nil
}

// updateTagsProtocol describes the messages of UpdateTags() streams.
type updateTagsProtocol struct {
	client tag_pb.UpdaterClient
}

func (p updateTagsProtocol) OpenStream(ctx context.Context) (grpc.BidiStreamingClient[tag_pb.UpdateTagsRequest, tag_pb.UpdateTagsResponse], error) {
	return p.client.UpdateTags(ctx)
}

func (updateTagsProtocol) NewHandshake(namespace object.Namespace) *tag_pb.UpdateTagsRequest {
	return tag_pb.UpdateTagsRequest_builder{
		Handshake: tag_pb.UpdateTagsRequest_Handshake_builder{
			Namespace: namespace.ToProto(),
		}.Build(),
	}.Build()
}

func (updateTagsProtocol) NewPerformOperationsRequest(leaseValidationContext *object_pb.LeaseValidationContext, operations []*tag_pb.UpdateTagsRequest_Operation) *tag_pb.UpdateTagsRequest {
	return tag_pb.UpdateTagsRequest_builder{
		PerformOperations: tag_pb.UpdateTagsRequest_PerformOperations_builder{
			LeaseValidationContext: leaseValidationContext,
			Operations:             operations,
		}.Build(),
	}.Build()
}

func (updateTagsProtocol) GetResults(response *tag_pb.UpdateTagsResponse) []*tag_pb.UpdateTagsResponse_Result {
	return response.GetResults()
}

func (updateTagsProtocol) GetMaximumMessageSizeBytes(namespace object.Namespace) int {
	return namespace.ReferenceFormat.GetMaximumObjectSizeBytes()
}
