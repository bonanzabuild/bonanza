package virtual_test

import (
	"context"
	"testing"
	"time"

	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_filesystem_virtual "bonanza.build/pkg/model/filesystem/virtual"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual"
	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestObjectBackedFileFactory(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	clock := NewMockClock(ctrl)
	inputTime := time.Unix(1320937200, 0)
	fileFactory := model_filesystem_virtual.NewObjectBackedFileFactory(
		ctx,
		model_filesystem.NewFileReader[object.LocalReference](nil, nil, nil),
		NewMockErrorLogger(ctrl),
		clock,
		inputTime,
	)
	const requested = virtual.AttributesMaskChangeID | virtual.AttributesMaskLastDataModificationTime

	requireTime := func(t *testing.T, f virtual.LinkableLeaf, expectedTime time.Time, expectedChangeID uint64) {
		var attributes virtual.Attributes
		f.VirtualGetAttributes(ctx, requested, &attributes)
		lastDataModificationTime, ok := attributes.GetLastDataModificationTime()
		require.True(t, ok)
		require.True(t, expectedTime.Equal(lastDataModificationTime), lastDataModificationTime)
		require.Equal(t, expectedChangeID, attributes.GetChangeID())
	}

	t.Run("Unmodified", func(t *testing.T) {
		// Files report the input time until it is set.
		f, err := fileFactory.LookupFile(model_filesystem.FileContentsEntry[object.LocalReference]{}, false)
		require.NoError(t, err)
		requireTime(t, f, inputTime, 0)
	})

	t.Run("SetTime", func(t *testing.T) {
		// The time that is set is retained, while other files
		// with the same contents are unaffected.
		f1, err := fileFactory.LookupFile(model_filesystem.FileContentsEntry[object.LocalReference]{}, false)
		require.NoError(t, err)
		f2, err := fileFactory.LookupFile(model_filesystem.FileContentsEntry[object.LocalReference]{}, false)
		require.NoError(t, err)

		var out virtual.Attributes
		require.Equal(t, virtual.StatusOK, f1.VirtualSetAttributes(ctx, (&virtual.Attributes{}).SetLastDataModificationTime(time.Unix(0, 0)), requested, &out))
		lastDataModificationTime, ok := out.GetLastDataModificationTime()
		require.True(t, ok)
		require.True(t, time.Unix(0, 0).Equal(lastDataModificationTime), lastDataModificationTime)
		requireTime(t, f1, time.Unix(0, 0), 1)
		requireTime(t, f2, inputTime, 0)

		// Requests that don't set the time leave it unchanged.
		require.Equal(t, virtual.StatusOK, f1.VirtualSetAttributes(ctx, &virtual.Attributes{}, requested, &out))
		requireTime(t, f1, time.Unix(0, 0), 1)

		// A zero time requests the current time.
		clock.EXPECT().Now().Return(time.Unix(1700000000, 0))
		require.Equal(t, virtual.StatusOK, f1.VirtualSetAttributes(ctx, (&virtual.Attributes{}).SetLastDataModificationTime(time.Time{}), requested, &out))
		requireTime(t, f1, time.Unix(1700000000, 0), 2)
	})

	t.Run("SetSize", func(t *testing.T) {
		// Requests that also change the contents are rejected
		// as a whole.
		f, err := fileFactory.LookupFile(model_filesystem.FileContentsEntry[object.LocalReference]{}, false)
		require.NoError(t, err)
		var out virtual.Attributes
		require.Equal(t, virtual.StatusErrAccess, f.VirtualSetAttributes(ctx, (&virtual.Attributes{}).SetLastDataModificationTime(time.Unix(0, 0)).SetSizeBytes(0), requested, &out))
		requireTime(t, f, inputTime, 0)
	})
}
