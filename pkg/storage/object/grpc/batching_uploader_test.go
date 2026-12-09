package grpc_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/object/grpc"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"go.uber.org/mock/gomock"
)

func newTestReference(i int) object.GlobalReference {
	return object.MustNewSHA256V1GlobalReference("hello/world", fmt.Sprintf("%064x", i+1), 100, 0, 0, 0)
}

func newCheckRequest(reference object.GlobalReference) *object_pb.UploadObjectRequest {
	return object_pb.UploadObjectRequest_builder{
		Namespace: object_pb.Namespace_builder{
			InstanceName:    "hello/world",
			ReferenceFormat: object_pb.ReferenceFormat_SHA256_V1,
		}.Build(),
		Reference: reference.GetRawReference(),
	}.Build()
}

func TestBatchingUploader(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	t.Run("Results", func(t *testing.T) {
		// Results of operations should be converted to the
		// equivalent UploadObjectResults.
		client := NewMockUploaderClient(ctrl)
		uploader := grpc.NewBatchingUploader(client, nil, grpc.BatchingUploaderConfiguration{
			MaximumInFlightCalls:        1,
			MaximumOperationsPerCall:    10,
			MaximumContentsBytesPerCall: 1 << 20,
		})

		for i, tc := range []struct {
			result         *object_pb.UploadObjectsResponse_Result
			expectedResult object.UploadObjectResult[[]byte]
			expectedErr    error
		}{
			{
				result: object_pb.UploadObjectsResponse_Result_builder{
					Complete: object_pb.UploadObjectResponse_Complete_builder{Lease: []byte{1, 2, 3}}.Build(),
				}.Build(),
				expectedResult: object.UploadObjectComplete[[]byte]{Lease: []byte{1, 2, 3}},
			},
			{
				result: object_pb.UploadObjectsResponse_Result_builder{
					Missing: &emptypb.Empty{},
				}.Build(),
				expectedResult: object.UploadObjectMissing[[]byte]{},
			},
			{
				result: object_pb.UploadObjectsResponse_Result_builder{
					Error: object_pb.UploadObjectsResponse_Error_builder{
						Code:    int32(codes.Unavailable),
						Message: "Disk on fire",
					}.Build(),
				}.Build(),
				expectedErr: status.Error(codes.Unavailable, "Disk on fire"),
			},
			{
				result: object_pb.UploadObjectsResponse_Result_builder{
					Error: &object_pb.UploadObjectsResponse_Error{},
				}.Build(),
				expectedErr: status.Error(codes.Internal, "Server returned an error result without an error code"),
			},
			{
				result:      &object_pb.UploadObjectsResponse_Result{},
				expectedErr: status.Error(codes.Internal, "Server returned a result of an unknown type"),
			},
		} {
			reference := newTestReference(i)
			client.EXPECT().UploadObjects(gomock.Any(), testutil.EqProto(t, object_pb.UploadObjectsRequest_builder{
				Requests: []*object_pb.UploadObjectRequest{newCheckRequest(reference)},
			}.Build())).Return(object_pb.UploadObjectsResponse_builder{
				Results: []*object_pb.UploadObjectsResponse_Result{tc.result},
			}.Build(), nil)

			result, err := uploader.UploadObject(ctx, reference, nil, nil, false)
			if tc.expectedErr != nil {
				testutil.RequireEqualStatus(t, tc.expectedErr, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expectedResult, result)
			}
		}
	})

	t.Run("CallFailure", func(t *testing.T) {
		// Failures of the call as a whole, or responses
		// containing the wrong number of results, should be
		// reported to all callers.
		client := NewMockUploaderClient(ctrl)
		uploader := grpc.NewBatchingUploader(client, nil, grpc.BatchingUploaderConfiguration{
			MaximumInFlightCalls:        1,
			MaximumOperationsPerCall:    10,
			MaximumContentsBytesPerCall: 1 << 20,
		})

		client.EXPECT().UploadObjects(gomock.Any(), gomock.Any()).Return(nil, status.Error(codes.Unavailable, "Server offline"))
		_, err := uploader.UploadObject(ctx, newTestReference(0), nil, nil, false)
		testutil.RequireEqualStatus(t, status.Error(codes.Unavailable, "Server offline"), err)

		client.EXPECT().UploadObjects(gomock.Any(), gomock.Any()).Return(&object_pb.UploadObjectsResponse{}, nil)
		_, err = uploader.UploadObject(ctx, newTestReference(0), nil, nil, false)
		testutil.RequireEqualStatus(t, status.Error(codes.Internal, "Server returned 0 results, even though 1 operations were requested"), err)
	})

	t.Run("Coalescing", func(t *testing.T) {
		// While the maximum number of calls is in flight,
		// operations should be queued. Once the call completes,
		// they should be sent as part of a smaller number of
		// calls, respecting the limits on the number of
		// operations and the size of the contents.
		client := NewMockUploaderClient(ctrl)
		uploader := grpc.NewBatchingUploader(client, nil, grpc.BatchingUploaderConfiguration{
			MaximumInFlightCalls:        1,
			MaximumOperationsPerCall:    3,
			MaximumContentsBytesPerCall: 150,
		})

		completeResult := object_pb.UploadObjectsResponse_Result_builder{
			Complete: object_pb.UploadObjectResponse_Complete_builder{Lease: []byte{1}}.Build(),
		}.Build()
		var batchSizes []int
		releaseFirstCall := make(chan struct{})
		client.EXPECT().UploadObjects(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, request *object_pb.UploadObjectsRequest, opts ...any) (*object_pb.UploadObjectsResponse, error) {
				if len(batchSizes) == 0 {
					<-releaseFirstCall
				}
				batchSizes = append(batchSizes, len(request.GetRequests()))
				results := make([]*object_pb.UploadObjectsResponse_Result, len(request.GetRequests()))
				for i := range results {
					results[i] = completeResult
				}
				return object_pb.UploadObjectsResponse_builder{Results: results}.Build(), nil
			},
		).Times(4)

		var wg sync.WaitGroup
		upload := func(i int, contents *object.Contents) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				reference := newTestReference(i)
				if contents != nil {
					reference = object.GlobalReference{InstanceName: reference.InstanceName, LocalReference: contents.GetLocalReference()}
				}
				result, err := uploader.UploadObject(ctx, reference, contents, nil, false)
				require.NoError(t, err)
				require.Equal(t, object.UploadObjectComplete[[]byte]{Lease: []byte{1}}, result)
			}()
		}

		// The first operation is sent immediately.
		upload(0, nil)
		require.Eventually(t, func() bool { return grpc.GetBatchingUploaderQueueLength(uploader) == 0 }, 10e9, 1e6)

		// The next operations are queued: four existence
		// checks and two objects with contents of 100 bytes,
		// which may not be placed in the same call.
		for i := 1; i <= 4; i++ {
			upload(i, nil)
		}
		require.Eventually(t, func() bool { return grpc.GetBatchingUploaderQueueLength(uploader) == 4 }, 10e9, 1e6)
		for i := 0; i < 2; i++ {
			payload := make([]byte, 100)
			payload[0] = byte(i)
			upload(0, object.MustNewContents(object_pb.ReferenceFormat_SHA256_V1, nil, payload))
			require.Eventually(t, func() bool { return grpc.GetBatchingUploaderQueueLength(uploader) == 5+i }, 10e9, 1e6)
		}

		close(releaseFirstCall)
		wg.Wait()
		require.Equal(t, []int{1, 3, 2, 1}, batchSizes)
	})
}
