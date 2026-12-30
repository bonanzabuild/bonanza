package grpc

import (
	"context"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/tag"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type resolver[TSignedValue any] struct {
	client                       tag_pb.ResolverClient
	leaseValidationContextSource object.LeaseValidationContextSource
	newSignedValue               func(m *tag_pb.SignedValue, referenceFormat object.ReferenceFormat, key tag.Key) (TSignedValue, error)
}

// NewResolver creates a tag resolver that forwards all requests to
// resolve tags to a storage frontend using gRPC. The signatures of the
// tags that are returned are validated.
func NewResolver(client tag_pb.ResolverClient) tag.Resolver[object.Namespace, tag.SignedValue] {
	return &resolver[tag.SignedValue]{
		client:         client,
		newSignedValue: tag.NewSignedValueFromProto,
	}
}

// NewStorageShardResolver creates a tag resolver that forwards all
// requests to resolve tags to a storage shard using gRPC. This is used
// by storage frontends.
//
// Lease validation contexts obtained from leaseValidationContextSource
// are attached to all requests. These allow storage shards to validate
// leases of objects against the watermark of the cluster they are part
// of. As storage shards only return tags whose signature they validated,
// the signatures of the tags they return are not validated again.
func NewStorageShardResolver(client tag_pb.ResolverClient, leaseValidationContextSource object.LeaseValidationContextSource) tag.Resolver[object.Namespace, tag.UnvalidatedSignedValue] {
	return &resolver[tag.UnvalidatedSignedValue]{
		client:                       client,
		leaseValidationContextSource: leaseValidationContextSource,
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

	request := tag_pb.ResolveTagRequest_builder{
		Namespace:        namespace.ToProto(),
		Key:              keyMessage,
		MinimumTimestamp: minimumTimestampMessage,
	}.Build()
	response, err := object.CallWithLeaseValidationContext(
		ctx,
		d.leaseValidationContextSource,
		func(leaseValidationContext *object_pb.LeaseValidationContext) (*tag_pb.ResolveTagResponse, error) {
			request.SetLeaseValidationContext(leaseValidationContext)
			return d.client.ResolveTag(ctx, request)
		},
	)
	if err != nil {
		var badSignedValue TSignedValue
		return badSignedValue, false, err
	}

	signedValue, err := d.newSignedValue(response.GetSignedValue(), namespace.ReferenceFormat, key)
	if err != nil {
		var badSignedValue TSignedValue
		return badSignedValue, false, util.StatusWrapWithCode(err, codes.Internal, "Received invalid signed value from server")
	}
	return signedValue, response.GetComplete(), nil
}
