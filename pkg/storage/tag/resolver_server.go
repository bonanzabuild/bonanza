package tag

import (
	"context"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type resolverServer[TSignedValue AnySignedValue[TSignedValue]] struct {
	resolver                      Resolver[object.Namespace, TSignedValue]
	processLeaseValidationContext func(leaseValidationContext *object_pb.LeaseValidationContext) error
}

// NewStorageShardResolverServer creates a gRPC server that is capable
// of resolving tags to an object, for use by storage shards. Requests
// are required to contain a lease validation context, which is
// processed by clusterWatermark.
//
// Storage frontends don't validate the signatures of the tags returned
// by storage shards. The resolver must therefore only return tags whose
// signature has been validated.
func NewStorageShardResolverServer(resolver Resolver[object.Namespace, SignedValue], clusterWatermark *object.Watermark) tag_pb.ResolverServer {
	return &resolverServer[SignedValue]{
		resolver: resolver,
		processLeaseValidationContext: func(leaseValidationContext *object_pb.LeaseValidationContext) error {
			if err := clusterWatermark.ProcessLeaseValidationContext(leaseValidationContext); err != nil {
				return util.StatusWrap(err, "Invalid lease validation context")
			}
			return nil
		},
	}
}

// NewStorageFrontendResolverServer creates a gRPC server that is capable
// of resolving tags to an object, for use by storage frontends. The
// signatures of the tags it returns are validated by clients.
//
// Requests containing a lease validation context are rejected. Such
// requests indicate that the storage frontend is misconfigured to
// forward requests to another storage frontend, instead of storage
// shards.
func NewStorageFrontendResolverServer(resolver Resolver[object.Namespace, UnvalidatedSignedValue]) tag_pb.ResolverServer {
	return &resolverServer[UnvalidatedSignedValue]{
		resolver: resolver,
		processLeaseValidationContext: func(leaseValidationContext *object_pb.LeaseValidationContext) error {
			if leaseValidationContext != nil {
				return status.Error(codes.InvalidArgument, "This server is not a storage shard, and does not accept lease validation contexts")
			}
			return nil
		},
	}
}

func (s *resolverServer[TSignedValue]) ResolveTag(ctx context.Context, request *tag_pb.ResolveTagRequest) (*tag_pb.ResolveTagResponse, error) {
	if err := s.processLeaseValidationContext(request.GetLeaseValidationContext()); err != nil {
		return nil, err
	}

	namespace, err := object.NewNamespace(request.GetNamespace())
	if err != nil {
		return nil, util.StatusWrap(err, "Invalid namespace")
	}

	key, err := NewKeyFromProto(request.GetKey())
	if err != nil {
		return nil, err
	}

	var minimumTimestamp *time.Time
	if ts := request.GetMinimumTimestamp(); ts != nil {
		if err := ts.CheckValid(); err != nil {
			return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid minimum timestamp")
		}
		v := ts.AsTime()
		minimumTimestamp = &v
	}

	signedValue, complete, err := s.resolver.ResolveTag(ctx, namespace, key, minimumTimestamp)
	if err != nil {
		return nil, err
	}
	return tag_pb.ResolveTagResponse_builder{
		SignedValue: signedValue.ToProto(),
		Complete:    complete,
	}.Build(), nil
}
