package grpc

import (
	"context"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/operationstream"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type uploader struct {
	leaseValidationContextSource object.LeaseValidationContextSource
	client                       *operationstream.Client[object.Namespace, object_pb.UploadObjectsRequest, object_pb.UploadObjectsResponse, *object_pb.UploadObjectsRequest_Operation, *object_pb.UploadObjectsResponse_Result]
}

// NewUploader creates an object uploader that forwards requests to
// store objects to a storage shard using gRPC. This is used by storage
// frontends.
//
// All operations of a given namespace are sent over a single
// UploadObjects() stream, which is created when needed. Operations are
// sent as soon as possible. Operations that are issued while previous
// ones are being sent are combined into a single message.
//
// Lease validation contexts obtained from leaseValidationContextSource
// are attached to all requests. These allow storage shards to validate
// leases of objects against the watermark of the cluster they are part
// of.
func NewUploader(client object_pb.UploaderClient, leaseValidationContextSource object.LeaseValidationContextSource) object.Uploader[object.GlobalReference, []byte] {
	return &uploader{
		leaseValidationContextSource: leaseValidationContextSource,
		client:                       operationstream.NewClient(uploadObjectsProtocol{client: client}),
	}
}

func (u *uploader) UploadObject(ctx context.Context, reference object.GlobalReference, contents *object.Contents, childrenLeases [][]byte, wantContentsIfIncomplete bool) (object.UploadObjectResult[[]byte], error) {
	operation := object_pb.UploadObjectsRequest_Operation_builder{
		Reference: reference.GetRawReference(),
	}.Build()
	// TODO: Perform multiple operations if the combined size of all
	// leases exceeds gRPC's maximum message size.
	operation.SetOutgoingReferencesLeases(childrenLeases)
	operation.SetWantContentsIfIncomplete(wantContentsIfIncomplete)
	if contents != nil {
		if x := contents.GetFullData(); x != nil {
			operation.SetContents(x)
		} else {
			operation.SetContents(nil)
		}
	}

	result, err := object.CallWithLeaseValidationContext(
		ctx,
		u.leaseValidationContextSource,
		func(leaseValidationContext *object_pb.LeaseValidationContext) (*object_pb.UploadObjectsResponse_Result, error) {
			return u.client.PerformOperation(ctx, reference.GetNamespace(), leaseValidationContext, operation)
		},
	)
	if err != nil {
		return nil, err
	}

	switch result.WhichType() {
	case object_pb.UploadObjectsResponse_Result_Complete_case:
		lease := result.GetComplete().GetLease()
		if len(lease) == 0 {
			return nil, status.Error(codes.Internal, "Server returned an empty lease for a complete object")
		}
		return object.UploadObjectComplete[[]byte]{
			Lease: lease,
		}, nil
	case object_pb.UploadObjectsResponse_Result_Incomplete_case:
		var incomplete object.UploadObjectIncomplete[[]byte]
		if contents := result.GetIncomplete().GetContents(); wantContentsIfIncomplete {
			incomplete.Contents, err = object.NewContentsFromFullData(reference.LocalReference, contents)
			if err != nil {
				return nil, util.StatusWrapWithCode(err, codes.Internal, "Server returned invalid object contents")
			}
		} else {
			if contents != nil {
				return nil, status.Error(codes.Internal, "Server returned object contents, even though the client did not requested them")
			}
		}

		wantLeases := result.GetIncomplete().GetWantOutgoingReferencesLeases()
		if len(wantLeases) == 0 {
			return nil, status.Error(codes.Internal, "Server returned an empty list of outgoing references for which leases are expired")
		}
		for i := 1; i < len(wantLeases); i++ {
			if wantLeases[i-1] >= wantLeases[i] {
				return nil, status.Error(codes.Internal, "Server returned list of outgoing references for which leases are expired that is not properly sorted")
			}
		}
		if degree := uint32(reference.GetDegree()); wantLeases[len(wantLeases)-1] >= degree {
			return nil, status.Error(codes.Internal, "List of outgoing references for which leases are expired contains indices that exceed the object's degree")
		}
		incomplete.WantOutgoingReferencesLeases = make([]int, 0, len(wantLeases))
		for _, lease := range wantLeases {
			incomplete.WantOutgoingReferencesLeases = append(incomplete.WantOutgoingReferencesLeases, int(lease))
		}
		return incomplete, nil
	case object_pb.UploadObjectsResponse_Result_Missing_case:
		if contents != nil {
			return nil, status.Error(codes.Internal, "Server reported the object as missing, even though contents were provided")
		}
		return object.UploadObjectMissing[[]byte]{}, nil
	default:
		return nil, status.Error(codes.Internal, "Server returned a result of an unknown type")
	}
}

// uploadObjectsProtocol describes the messages of UploadObjects()
// streams.
type uploadObjectsProtocol struct {
	client object_pb.UploaderClient
}

func (p uploadObjectsProtocol) OpenStream(ctx context.Context) (grpc.BidiStreamingClient[object_pb.UploadObjectsRequest, object_pb.UploadObjectsResponse], error) {
	return p.client.UploadObjects(ctx)
}

func (uploadObjectsProtocol) NewHandshake(namespace object.Namespace) *object_pb.UploadObjectsRequest {
	return object_pb.UploadObjectsRequest_builder{
		Handshake: object_pb.UploadObjectsRequest_Handshake_builder{
			Namespace: namespace.ToProto(),
		}.Build(),
	}.Build()
}

func (uploadObjectsProtocol) NewPerformOperationsRequest(leaseValidationContext *object_pb.LeaseValidationContext, operations []*object_pb.UploadObjectsRequest_Operation) *object_pb.UploadObjectsRequest {
	return object_pb.UploadObjectsRequest_builder{
		PerformOperations: object_pb.UploadObjectsRequest_PerformOperations_builder{
			LeaseValidationContext: leaseValidationContext,
			Operations:             operations,
		}.Build(),
	}.Build()
}

func (uploadObjectsProtocol) GetResults(response *object_pb.UploadObjectsResponse) []*object_pb.UploadObjectsResponse_Result {
	return response.GetResults()
}

// GetMaximumMessageSizeBytes returns the maximum size of objects, as
// these are guaranteed to fit in a message.
func (uploadObjectsProtocol) GetMaximumMessageSizeBytes(namespace object.Namespace) int {
	return namespace.ReferenceFormat.GetMaximumObjectSizeBytes()
}
