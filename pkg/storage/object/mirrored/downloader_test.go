package mirrored_test

import (
	"context"
	"testing"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/object/mirrored"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.uber.org/mock/gomock"
)

func TestDownloader(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)

	backendA := NewMockObjectStore(ctrl)
	backendB := NewMockObjectStore(ctrl)
	errorLogger := NewMockErrorLogger(ctrl)
	contents := object.MustNewContents(object_pb.ReferenceFormat_SHA256_V1, nil, []byte("Hello"))
	reference := object.GlobalReference{
		InstanceName:   util.Must(object.NewInstanceName("hello/world")),
		LocalReference: contents.GetLocalReference(),
	}

	for _, order := range []struct {
		name               string
		firstBackendName   string
		secondBackendName  string
		firstBackend       *MockObjectStore
		secondBackend      *MockObjectStore
		precedingDownloads int
	}{
		{"AThenB", "Backend A", "Backend B", backendA, backendB, 0},
		{"BThenA", "Backend B", "Backend A", backendB, backendA, 1},
	} {
		t.Run(order.name, func(t *testing.T) {
			newDownloader := func() object.Downloader[object.GlobalReference] {
				// Backends are accessed in alternating order.
				downloader := mirrored.NewDownloader(backendA, backendB, errorLogger)
				for range order.precedingDownloads {
					backendA.EXPECT().DownloadObject(ctx, reference).Return(contents, nil)
					_, err := downloader.DownloadObject(ctx, reference)
					require.NoError(t, err)
				}
				return downloader
			}

			t.Run("SuccessFirst", func(t *testing.T) {
				downloader := newDownloader()
				order.firstBackend.EXPECT().DownloadObject(ctx, reference).Return(contents, nil)

				actualContents, err := downloader.DownloadObject(ctx, reference)
				require.NoError(t, err)
				require.Equal(t, contents, actualContents)
			})

			t.Run("FailureFirst", func(t *testing.T) {
				downloader := newDownloader()
				order.firstBackend.EXPECT().DownloadObject(ctx, reference).Return(nil, status.Error(codes.Unavailable, "Server offline"))

				_, err := downloader.DownloadObject(ctx, reference)
				testutil.RequireEqualStatus(t, status.Error(codes.Unavailable, order.firstBackendName+": Server offline"), err)
			})

			t.Run("FailureSecond", func(t *testing.T) {
				downloader := newDownloader()
				order.firstBackend.EXPECT().DownloadObject(ctx, reference).Return(nil, status.Error(codes.NotFound, "Object not found"))
				order.secondBackend.EXPECT().DownloadObject(ctx, reference).Return(nil, status.Error(codes.Unavailable, "Server offline"))

				_, err := downloader.DownloadObject(ctx, reference)
				testutil.RequireEqualStatus(t, status.Error(codes.Unavailable, order.secondBackendName+": Server offline"), err)
			})

			t.Run("NotFound", func(t *testing.T) {
				downloader := newDownloader()
				order.firstBackend.EXPECT().DownloadObject(ctx, reference).Return(nil, status.Error(codes.NotFound, "Object not found"))
				order.secondBackend.EXPECT().DownloadObject(ctx, reference).Return(nil, status.Error(codes.NotFound, "Object not found"))

				_, err := downloader.DownloadObject(ctx, reference)
				testutil.RequireEqualStatus(t, status.Error(codes.NotFound, "Object not found"), err)
			})

			t.Run("SuccessReplicated", func(t *testing.T) {
				downloader := newDownloader()
				order.firstBackend.EXPECT().DownloadObject(ctx, reference).Return(nil, status.Error(codes.NotFound, "Object not found"))
				order.secondBackend.EXPECT().DownloadObject(ctx, reference).Return(contents, nil)
				order.firstBackend.EXPECT().UploadObject(ctx, reference, contents, nil, false, false).
					Return(object.UploadObjectComplete[any]{Lease: "Lease"}, nil)

				actualContents, err := downloader.DownloadObject(ctx, reference)
				require.NoError(t, err)
				require.Equal(t, contents, actualContents)
			})

			t.Run("SuccessReplicationFailure", func(t *testing.T) {
				// The object should be returned, even
				// if it can't be written to the replica
				// in which it is absent.
				downloader := newDownloader()
				order.firstBackend.EXPECT().DownloadObject(ctx, reference).Return(nil, status.Error(codes.NotFound, "Object not found"))
				order.secondBackend.EXPECT().DownloadObject(ctx, reference).Return(contents, nil)
				order.firstBackend.EXPECT().UploadObject(ctx, reference, contents, nil, false, false).
					Return(nil, status.Error(codes.Unavailable, "Server offline"))
				errorLogger.EXPECT().Log(testutil.EqStatus(t, status.Errorf(codes.Unavailable, "%s: Failed to replicate object with reference %s: Server offline", order.firstBackendName, reference)))

				actualContents, err := downloader.DownloadObject(ctx, reference)
				require.NoError(t, err)
				require.Equal(t, contents, actualContents)
			})

			t.Run("SuccessReplicationCanceled", func(t *testing.T) {
				// There is no need to log errors that
				// are caused by the caller no longer
				// being interested in the object.
				downloader := newDownloader()
				ctxWithCancel, cancel := context.WithCancel(ctx)
				order.firstBackend.EXPECT().DownloadObject(ctxWithCancel, reference).Return(nil, status.Error(codes.NotFound, "Object not found"))
				order.secondBackend.EXPECT().DownloadObject(ctxWithCancel, reference).Return(contents, nil)
				order.firstBackend.EXPECT().UploadObject(ctxWithCancel, reference, contents, nil, false, false).
					DoAndReturn(func(context.Context, object.GlobalReference, *object.Contents, []any, bool, bool) (object.UploadObjectResult[any], error) {
						cancel()
						return nil, status.Error(codes.Canceled, "context canceled")
					})

				actualContents, err := downloader.DownloadObject(ctxWithCancel, reference)
				require.NoError(t, err)
				require.Equal(t, contents, actualContents)
			})
		})
	}
}
