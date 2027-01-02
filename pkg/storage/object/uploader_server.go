package object

import (
	"context"
	"time"

	"bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/operationstream"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type uploaderServer struct {
	uploader             Uploader[GlobalReference, []byte]
	clusterWatermark     *Watermark
	getWatermark         func() (time.Time, time.Time)
	objectStoreSemaphore *semaphore.Weighted
}

// NewUploaderServer creates a gRPC server object for exposing an
// Uploader. This is used by storage shards to make objects contained
// in their object store accessible to storage frontends.
//
// Requests are required to contain a lease validation context, which
// is processed by clusterWatermark. getWatermark is used to report the
// watermark of the storage shard to storage frontends, together with
// the current time.
//
// Every operation received through UploadObjects() holds a unit of
// objectStoreSemaphore from the moment it is received, until its result
// has been sent. The semaphore is shared by all streams, and may also
// be shared with other users of the object store.
func NewUploaderServer(uploader Uploader[GlobalReference, []byte], clusterWatermark *Watermark, getWatermark func() (watermark, now time.Time), objectStoreSemaphore *semaphore.Weighted) object.UploaderServer {
	return &uploaderServer{
		uploader:             uploader,
		clusterWatermark:     clusterWatermark,
		getWatermark:         getWatermark,
		objectStoreSemaphore: objectStoreSemaphore,
	}
}

func (s *uploaderServer) UploadObjects(stream grpc.BidiStreamingServer[object.UploadObjectsRequest, object.UploadObjectsResponse]) error {
	return operationstream.Serve(
		stream,
		s.objectStoreSemaphore,
		func(request *object.UploadObjectsRequest) (operationstream.Operations[*object.UploadObjectsRequest, *object.UploadObjectsRequest_Operation, *object.UploadObjectsResponse_Result], error) {
			// The first message is a handshake, providing the
			// namespace to which all operations apply.
			handshake := request.GetHandshake()
			if handshake == nil {
				return nil, status.Error(codes.InvalidArgument, "Initial message from client did not contain a handshake")
			}
			namespace, err := NewNamespace(handshake.GetNamespace())
			if err != nil {
				return nil, util.StatusWrap(err, "Invalid namespace")
			}
			return &uploadObjectsOperations{
				server:    s,
				namespace: namespace,
			}, nil
		},
		func(results []*object.UploadObjectsResponse_Result) *object.UploadObjectsResponse {
			return object.UploadObjectsResponse_builder{
				Results: results,
			}.Build()
		},
	)
}

// uploadObjectsOperations performs the operations received through a
// single UploadObjects() stream.
type uploadObjectsOperations struct {
	server    *uploaderServer
	namespace Namespace
}

func (o *uploadObjectsOperations) Get(request *object.UploadObjectsRequest) ([]*object.UploadObjectsRequest_Operation, error, error) {
	performOperations := request.GetPerformOperations()
	if performOperations == nil {
		return nil, nil, status.Error(codes.InvalidArgument, "Client sent a message that does not contain operations")
	}
	if err := o.server.clusterWatermark.ProcessLeaseValidationContext(performOperations.GetLeaseValidationContext()); err != nil {
		return performOperations.GetOperations(), util.StatusWrap(err, "Invalid lease validation context"), nil
	}
	return performOperations.GetOperations(), nil, nil
}

// GetMaximumMessageSizeBytes returns the maximum size of objects, as
// these are guaranteed to fit in a message.
func (o *uploadObjectsOperations) GetMaximumMessageSizeBytes() int {
	return o.namespace.ReferenceFormat.GetMaximumObjectSizeBytes()
}

func (uploadObjectsOperations) NewErrorResult(err *status.Status) *object.UploadObjectsResponse_Result {
	return object.UploadObjectsResponse_Result_builder{
		Error: err.Proto(),
	}.Build()
}

func (o *uploadObjectsOperations) Perform(ctx context.Context, operation *object.UploadObjectsRequest_Operation) (*object.UploadObjectsResponse_Result, error) {
	reference, err := o.namespace.NewGlobalReference(operation.GetReference())
	if err != nil {
		return nil, util.StatusWrap(err, "Invalid reference")
	}
	var contents *Contents
	if data := operation.GetContents(); len(data) > 0 {
		contents, err = NewContentsFromFullData(reference.LocalReference, data)
		if err != nil {
			return nil, util.StatusWrap(err, "Invalid object contents")
		}
	}

	degree := reference.GetDegree()
	if l := len(operation.GetOutgoingReferencesLeases()); l != 0 && l != degree {
		return nil, status.Errorf(codes.InvalidArgument, "Client provided %d leases, even though the object has a degree of %d", l, degree)
	}

	if operation.GetWantContentsIfIncomplete() {
		if contents != nil {
			return nil, status.Error(codes.InvalidArgument, "Client requested the object's contents, even though it is already in possession of them")
		}
		if degree == 0 {
			return nil, status.Error(codes.InvalidArgument, "Client requested the object's contents, even though the object does not have any outgoing references")
		}
	}

	result, err := o.server.uploader.UploadObject(
		ctx,
		reference,
		contents,
		operation.GetOutgoingReferencesLeases(),
		operation.GetWantContentsIfIncomplete(),
	)
	if err != nil {
		return nil, err
	}

	response := &object.UploadObjectsResponse_Result{}
	switch resultData := result.(type) {
	case UploadObjectComplete[[]byte]:
		response.SetComplete(object.UploadObjectsResponse_Result_Complete_builder{
			Lease: resultData.Lease,
		}.Build())
	case UploadObjectIncomplete[[]byte]:
		var contents []byte
		if resultData.Contents != nil {
			contents = resultData.Contents.GetFullData()
		}
		wantLeases := make([]uint32, 0, len(resultData.WantOutgoingReferencesLeases))
		for _, lease := range resultData.WantOutgoingReferencesLeases {
			wantLeases = append(wantLeases, uint32(lease))
		}
		response.SetIncomplete(object.UploadObjectsResponse_Result_Incomplete_builder{
			Contents:                     contents,
			WantOutgoingReferencesLeases: wantLeases,
		}.Build())
	case UploadObjectMissing[[]byte]:
		response.SetMissing(&emptypb.Empty{})
	default:
		panic("unexpected upload object result")
	}
	return response, nil
}

func (s *uploaderServer) GetWatermark(ctx context.Context, request *emptypb.Empty) (*object.GetWatermarkResponse, error) {
	watermark, obtainedAt := s.getWatermark()
	response := object.Watermark_builder{
		ObtainedAt: timestamppb.New(obtainedAt),
	}.Build()
	if !watermark.IsZero() {
		response.SetWatermark(timestamppb.New(watermark))
	}
	return object.GetWatermarkResponse_builder{
		Watermark:   response,
		Incarnation: s.clusterWatermark.GetIncarnation(),
	}.Build(), nil
}
