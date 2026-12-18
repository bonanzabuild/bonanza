package bar

import (
	"context"
	"testing"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
)

// blockingDownloader is an implementation of object.Downloader for
// which downloads only complete when canceled.
type blockingDownloader struct{}

func (blockingDownloader) DownloadObject(ctx context.Context, reference object.LocalReference) (*object.Contents, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestParentPrefetcherPriority(t *testing.T) {
	leaf := object.MustNewContents(object_pb.ReferenceFormat_SHA256_V1, nil, []byte("leaf")).LocalReference
	newParent := func(payload string) object.LocalReference {
		return object.MustNewContents(object_pb.ReferenceFormat_SHA256_V1, []object.LocalReference{leaf}, []byte(payload)).LocalReference
	}
	parent1, parent2, parent3 := newParent("1"), newParent("2"), newParent("3")

	ctx, cancel := context.WithCancel(t.Context())
	group, groupCtx := errgroup.WithContext(ctx)
	defer func() {
		cancel()
		require.NoError(t, group.Wait())
	}()
	pp := newParentPrefetcher(
		groupCtx,
		group,
		blockingDownloader{},
		semaphore.NewWeighted(10),
		object.NewLimit(object_pb.Limit_builder{Count: 1, SizeBytes: 1000}.Build()),
	)
	requireDownloading := func(expected ...object.LocalReference) {
		t.Helper()
		pp.lock.Lock()
		defer pp.lock.Unlock()
		var actual []object.LocalReference
		idle := false
		for p := pp.sentinel.next; p != &pp.sentinel; p = p.next {
			idle = idle || p == pp.firstIdle
			require.Equal(t, idle, p.download == nil, "All parents before firstIdle should be downloading, and none after it")
			if p.download != nil {
				actual = append(actual, p.reference)
			}
		}
		require.Equal(t, expected, actual)
	}

	pp.prefetchNext([]object.LocalReference{parent2, parent3})
	requireDownloading(parent2)

	// If a parent that is already being downloaded is announced
	// again, but is preceded by one that is needed earlier, the
	// latter should be given priority.
	pp.prefetchNext([]object.LocalReference{parent1, parent2})
	requireDownloading(parent1)

	// Taking a parent should release its capacity, causing the next
	// call to download the one following it.
	pp.take(parent1)
	pp.prefetchNext(nil)
	requireDownloading(parent2)
}
