package grpc

import (
	"context"
	"sync"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// BatchingUploaderConfiguration contains the limits that are applied
// by NewBatchingUploader() when combining operations into calls.
type BatchingUploaderConfiguration struct {
	// The maximum number of UploadObjects() calls in flight.
	MaximumInFlightCalls int
	// The maximum number of operations contained in a single call.
	MaximumOperationsPerCall int
	// The maximum combined size of object contents contained in a
	// single call. A single object exceeding this limit is still
	// sent, using a call of its own.
	MaximumContentsBytesPerCall int
}

type pendingUpload struct {
	ctx                      context.Context
	reference                object.GlobalReference
	contents                 *object.Contents
	wantContentsIfIncomplete bool
	request                  *object_pb.UploadObjectRequest

	done   chan struct{}
	result object.UploadObjectResult[[]byte]
	err    error
}

type batchingUploader struct {
	client                       object_pb.UploaderClient
	leaseValidationContextSource object.LeaseValidationContextSource
	configuration                BatchingUploaderConfiguration

	lock          sync.Mutex
	queue         []*pendingUpload
	inFlightCalls int
}

// NewBatchingUploader creates an object uploader that forwards requests
// to store objects to a storage shard using gRPC, similar to
// NewUploader(). Instead of issuing a separate UploadObject() call for
// each operation, concurrent operations are combined into
// UploadObjects() calls.
//
// Batching does not introduce any delays. If fewer than the maximum
// number of calls are in flight, operations are sent immediately.
// Operations only accumulate while all call slots are occupied, meaning
// that the batch size automatically adapts to the load of the shard.
func NewBatchingUploader(client object_pb.UploaderClient, leaseValidationContextSource object.LeaseValidationContextSource, configuration BatchingUploaderConfiguration) object.Uploader[object.GlobalReference, []byte] {
	return &batchingUploader{
		client:                       client,
		leaseValidationContextSource: leaseValidationContextSource,
		configuration:                configuration,
	}
}

func (u *batchingUploader) UploadObject(ctx context.Context, reference object.GlobalReference, contents *object.Contents, childrenLeases [][]byte, wantContentsIfIncomplete bool) (object.UploadObjectResult[[]byte], error) {
	p := &pendingUpload{
		ctx:                      ctx,
		reference:                reference,
		contents:                 contents,
		wantContentsIfIncomplete: wantContentsIfIncomplete,
		request:                  newUploadObjectRequest(reference, contents, childrenLeases, wantContentsIfIncomplete),
		done:                     make(chan struct{}),
	}

	u.lock.Lock()
	u.queue = append(u.queue, p)
	if u.inFlightCalls < u.configuration.MaximumInFlightCalls {
		u.inFlightCalls++
		go u.sendBatches()
	}
	u.lock.Unlock()

	select {
	case <-p.done:
		return p.result, p.err
	case <-ctx.Done():
		// The operation may still be sent. This is harmless,
		// as operations are idempotent.
		return nil, util.StatusFromContext(ctx)
	}
}

// sendBatches repeatedly sends calls containing queued operations, until
// the queue is empty.
func (u *batchingUploader) sendBatches() {
	for {
		u.lock.Lock()
		var batch []*pendingUpload
		contentsBytes := 0
		for len(u.queue) > 0 && len(batch) < u.configuration.MaximumOperationsPerCall {
			p := u.queue[0]
			sizeBytes := len(p.request.GetContents())
			if len(batch) > 0 && contentsBytes+sizeBytes > u.configuration.MaximumContentsBytesPerCall {
				break
			}
			u.queue[0] = nil
			u.queue = u.queue[1:]
			if p.ctx.Err() != nil {
				// Caller is no longer waiting.
				continue
			}
			batch = append(batch, p)
			contentsBytes += sizeBytes
		}
		if len(u.queue) == 0 {
			// Release the memory of the backing array.
			u.queue = nil
		}
		if len(batch) == 0 {
			u.inFlightCalls--
			u.lock.Unlock()
			return
		}
		u.lock.Unlock()

		u.sendBatch(batch)
	}
}

func (u *batchingUploader) sendBatch(batch []*pendingUpload) {
	requests := make([]*object_pb.UploadObjectRequest, 0, len(batch))
	for _, p := range batch {
		requests = append(requests, p.request)
	}
	request := object_pb.UploadObjectsRequest_builder{
		Requests: requests,
	}.Build()

	// The call is shared by multiple callers. Don't let it be
	// interrupted if the first caller is no longer interested.
	ctx := context.WithoutCancel(batch[0].ctx)
	response, err := object.CallWithLeaseValidationContext(
		ctx,
		u.leaseValidationContextSource,
		func(leaseValidationContext *object_pb.LeaseValidationContext) (*object_pb.UploadObjectsResponse, error) {
			request.SetLeaseValidationContext(leaseValidationContext)
			return u.client.UploadObjects(ctx, request)
		},
	)
	if err == nil && len(response.GetResults()) != len(batch) {
		err = status.Errorf(codes.Internal, "Server returned %d results, even though %d operations were requested", len(response.GetResults()), len(batch))
	}
	if err != nil {
		for _, p := range batch {
			p.err = err
			close(p.done)
		}
		return
	}

	for i, result := range response.GetResults() {
		p := batch[i]
		switch result.WhichType() {
		case object_pb.UploadObjectsResponse_Result_Complete_case:
			p.result, p.err = convertUploadObjectResponse(
				p.reference,
				p.contents,
				p.wantContentsIfIncomplete,
				object_pb.UploadObjectResponse_builder{Complete: result.GetComplete()}.Build(),
			)
		case object_pb.UploadObjectsResponse_Result_Incomplete_case:
			p.result, p.err = convertUploadObjectResponse(
				p.reference,
				p.contents,
				p.wantContentsIfIncomplete,
				object_pb.UploadObjectResponse_builder{Incomplete: result.GetIncomplete()}.Build(),
			)
		case object_pb.UploadObjectsResponse_Result_Missing_case:
			if p.contents != nil {
				p.err = status.Error(codes.Internal, "Server reported the object as missing, even though contents were provided")
			} else {
				p.result = object.UploadObjectMissing[[]byte]{}
			}
		case object_pb.UploadObjectsResponse_Result_Error_case:
			e := result.GetError()
			if code := codes.Code(e.GetCode()); code == codes.OK {
				p.err = status.Error(codes.Internal, "Server returned an error result without an error code")
			} else {
				p.err = status.Error(code, e.GetMessage())
			}
		default:
			p.err = status.Error(codes.Internal, "Server returned a result of an unknown type")
		}
		close(p.done)
	}
}
