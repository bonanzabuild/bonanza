package virtual_test

import (
	"context"
	"testing"
	"time"

	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_filesystem_virtual "bonanza.build/pkg/model/filesystem/virtual"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual"
	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestObjectInitializedFileFactory(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	fileAllocator := NewMockFileAllocator(ctrl)
	inputTime := time.Unix(1320937200, 0)
	fileFactory := model_filesystem_virtual.NewObjectInitializedFileFactory(
		ctx,
		model_filesystem.NewFileReader[object.LocalReference](nil, nil, nil),
		fileAllocator,
		inputTime,
	)

	t.Run("Success", func(t *testing.T) {
		// The file is given the input time before it is
		// returned, so that it does not report the time at
		// which it was created.
		file := NewMockLinkableLeaf(ctrl)
		fileAllocator.EXPECT().NewFile(gomock.Any(), true, uint64(0), virtual.ShareMask(0)).Return(file, nil)
		file.EXPECT().VirtualSetAttributes(ctx, (&virtual.Attributes{}).SetLastDataModificationTime(inputTime), virtual.AttributesMask(0), gomock.Any()).
			Return(virtual.StatusOK)

		f, err := fileFactory.LookupFile(model_filesystem.FileContentsEntry[object.LocalReference]{}, true)
		require.NoError(t, err)
		require.Equal(t, file, f)
	})
	t.Run("SetAttributesFailure", func(t *testing.T) {
		// A file that refuses the time is released.
		file := NewMockLinkableLeaf(ctrl)
		fileAllocator.EXPECT().NewFile(gomock.Any(), false, uint64(0), virtual.ShareMask(0)).Return(file, nil)
		file.EXPECT().VirtualSetAttributes(ctx, gomock.Any(), virtual.AttributesMask(0), gomock.Any()).
			Return(virtual.StatusErrIO)
		file.EXPECT().Unlink()

		_, err := fileFactory.LookupFile(model_filesystem.FileContentsEntry[object.LocalReference]{}, false)
		testutil.RequireEqualStatus(t, status.Errorf(codes.Internal, "Failed to set modification time of file: status %d", virtual.StatusErrIO), err)
	})
}
