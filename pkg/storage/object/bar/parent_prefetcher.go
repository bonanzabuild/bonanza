package bar

import (
	"context"
	"slices"
	"sync"

	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
)

// parentDownload is the state of a parent object that is being
// downloaded, or has been downloaded.
type parentDownload struct {
	cancel context.CancelFunc

	// Fields that may only be accessed after done is closed.
	done     chan struct{}
	contents *object.Contents
	err      error
}

// prefetchableParent is a parent object that is known to be needed in
// the future.
type prefetchableParent struct {
	reference      object.LocalReference
	previous, next *prefetchableParent

	// The download of the object, if started. Capacity is held for
	// as long as this field is set.
	download *parentDownload
}

func (p *prefetchableParent) insertAfter(previous *prefetchableParent) {
	p.previous, p.next = previous, previous.next
	p.previous.next, p.next.previous = p, p
}

func (p *prefetchableParent) remove() {
	p.previous.next, p.next.previous = p.next, p.previous
	p.previous, p.next = nil, nil
}

// parentPrefetcher downloads parent objects before the writer needs
// them. Once a parent has been downloaded, it proceeds to download the
// parents among its children.
//
// The prefetcher attempts to predict the order in which the writer
// needs parents. These predictions only affect performance. They may be
// inaccurate if parents are referenced repeatedly.
type parentPrefetcher struct {
	context           context.Context
	group             *errgroup.Group
	downloader        object.Downloader[object.LocalReference]
	downloadSemaphore *semaphore.Weighted

	lock              sync.Mutex
	remainingCapacity object.Limit

	// Parents that have been requested by the writer, and therefore
	// no longer need to be considered.
	taken map[object.LocalReference]struct{}

	// Parents that are expected to be needed, both as a map and as
	// a circular list that is sorted by the order in which they are
	// needed. The list starts and ends with a sentinel.
	parents  map[object.LocalReference]*prefetchableParent
	sentinel prefetchableParent

	// The first parent in the list that is not being downloaded,
	// or the sentinel if there is none. No parents after it are
	// being downloaded.
	firstIdle *prefetchableParent
}

func newParentPrefetcher(
	ctx context.Context,
	group *errgroup.Group,
	downloader object.Downloader[object.LocalReference],
	downloadSemaphore *semaphore.Weighted,
	capacity object.Limit,
) *parentPrefetcher {
	pp := &parentPrefetcher{
		context:           ctx,
		group:             group,
		downloader:        downloader,
		downloadSemaphore: downloadSemaphore,
		remainingCapacity: capacity,
		taken:             map[object.LocalReference]struct{}{},
		parents:           map[object.LocalReference]*prefetchableParent{},
	}
	pp.sentinel.previous, pp.sentinel.next = &pp.sentinel, &pp.sentinel
	pp.firstIdle = &pp.sentinel
	return pp
}

// take returns the download of a parent that is needed immediately,
// starting it if needed. The parent no longer counts towards the
// capacity of the prefetcher.
func (pp *parentPrefetcher) take(reference object.LocalReference) *parentDownload {
	pp.lock.Lock()
	defer pp.lock.Unlock()

	pp.taken[reference] = struct{}{}
	if p, ok := pp.parents[reference]; ok {
		if pp.firstIdle == p {
			pp.firstIdle = p.next
		}
		p.remove()
		delete(pp.parents, reference)
		if p.download != nil {
			pp.remainingCapacity.ReleaseSingleObject(reference)
			return p.download
		}
	}
	return pp.startDownload(reference, nil)
}

// prefetchNext announces the parents that are needed next, in that
// order, before any of the ones that were announced previously.
func (pp *parentPrefetcher) prefetchNext(references []object.LocalReference) {
	pp.lock.Lock()
	defer pp.lock.Unlock()

	previous := &pp.sentinel
	for _, reference := range references {
		p, ok := pp.parents[reference]
		if ok {
			if pp.firstIdle == p {
				pp.firstIdle = p.next
			}
			p.remove()
		} else {
			p = &prefetchableParent{reference: reference}
			pp.parents[reference] = p
		}
		p.insertAfter(previous)
		previous = p
	}
	pp.startDownloads(pp.sentinel.next, len(references))
}

// prefetchChildren is called when a parent has been prefetched. The
// parents among its children are needed directly after it.
func (pp *parentPrefetcher) prefetchChildren(p *prefetchableParent, d *parentDownload) {
	var references []object.LocalReference
	for i := range d.contents.GetDegree() {
		if reference := d.contents.GetOutgoingReference(i); reference.GetHeight() > 0 {
			references = append(references, reference)
		}
	}
	slices.SortFunc(references, object.LocalReference.CompareByHeight)

	pp.lock.Lock()
	defer pp.lock.Unlock()

	if pp.parents[p.reference] != p || p.download != d {
		// The parent was taken by the writer, which announces
		// the children by itself, or the download was canceled.
		return
	}
	previous, insertedCount := p, 0
	for _, reference := range references {
		if _, ok := pp.taken[reference]; ok {
			continue
		}
		if _, ok := pp.parents[reference]; ok {
			continue
		}
		child := &prefetchableParent{reference: reference}
		pp.parents[reference] = child
		child.insertAfter(previous)
		previous = child
		insertedCount++
	}
	pp.startDownloads(p.next, insertedCount)
}

// startDownloads starts downloading parents that were just inserted
// into the list, canceling downloads of parents following them if there
// is insufficient capacity. If capacity remains, it is used to download
// other parents.
func (pp *parentPrefetcher) startDownloads(p *prefetchableParent, insertedCount int) {
	// Canceling downloads may cause firstIdle to refer to one of the
	// parents that were inserted. The second loop then applies to
	// the ones that remain.
	for ; insertedCount > 0 && p != pp.firstIdle; insertedCount-- {
		if p.download == nil && !pp.acquireByCanceling(p) {
			pp.firstIdle = p
			return
		}
		p = p.next
	}
	for pp.firstIdle != &pp.sentinel && pp.remainingCapacity.AcquireSingleObject(pp.firstIdle.reference) {
		pp.firstIdle.download = pp.startDownload(pp.firstIdle.reference, pp.firstIdle)
		pp.firstIdle = pp.firstIdle.next
	}
}

// acquireByCanceling starts downloading a parent. If needed, downloads
// of parents following it are canceled, starting with the one that is
// needed last. Upon failure, no parents following it are being
// downloaded.
func (pp *parentPrefetcher) acquireByCanceling(p *prefetchableParent) bool {
	for !pp.remainingCapacity.AcquireSingleObject(p.reference) {
		victim := pp.firstIdle.previous
		if victim == p {
			return false
		}
		pp.firstIdle = victim
		if victim.download != nil {
			victim.download.cancel()
			victim.download = nil
			pp.remainingCapacity.ReleaseSingleObject(victim.reference)
		}
	}
	p.download = pp.startDownload(p.reference, p)
	return true
}

// startDownload starts downloading a parent in the background. If the
// parent is being prefetched, its children are prefetched afterwards.
func (pp *parentPrefetcher) startDownload(reference object.LocalReference, p *prefetchableParent) *parentDownload {
	ctx, cancel := context.WithCancel(pp.context)
	d := &parentDownload{
		cancel: cancel,
		done:   make(chan struct{}),
	}
	pp.group.Go(func() error {
		// Errors are only reported once the parent is needed, as
		// the download may be canceled before that.
		if d.err = util.AcquireSemaphore(ctx, pp.downloadSemaphore, 1); d.err == nil {
			d.contents, d.err = pp.downloader.DownloadObject(ctx, reference)
			pp.downloadSemaphore.Release(1)
		}
		close(d.done)
		if d.err == nil && p != nil {
			pp.prefetchChildren(p, d)
		}
		return nil
	})
	return d
}
