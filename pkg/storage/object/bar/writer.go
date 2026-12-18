package bar

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"slices"

	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// WritableFile is the file to which Write() writes an archive. It is
// implemented by *os.File.
type WritableFile interface {
	io.WriterAt
	Sync() error
}

// Write an archive containing an object and all objects that are
// reachable from it. The file must be empty.
//
// The resulting file only depends on the root reference. The limit and
// semaphore only affect performance. The limit bounds the number and
// total size of parent objects that are held in memory. The semaphore
// bounds the number of objects that are downloaded in parallel.
//
// The header is written last, after all other data has been
// synchronized to disk. This means that if writing is interrupted, the
// resulting file is not recognized as being an archive.
func Write(
	ctx context.Context,
	f WritableFile,
	downloader object.Downloader[object.LocalReference],
	rootReference object.LocalReference,
	maximumParentsLimit object.Limit,
	downloadSemaphore *semaphore.Weighted,
) error {
	// Reserve enough capacity to hold on to all parents along any
	// path in the graph. This guarantees forward progress. Any
	// capacity that remains is used to download parents before they
	// are needed.
	prefetchCapacity := maximumParentsLimit
	if !prefetchCapacity.AcquireParentAndChildren(rootReference) {
		return status.Error(codes.InvalidArgument, "Height or maximum total parents size of the root object exceeds the configured limit")
	}

	group, groupCtx := errgroup.WithContext(ctx)
	referenceFormat := rootReference.GetReferenceFormat()
	w := writer{
		context:           groupCtx,
		group:             group,
		file:              f,
		downloader:        downloader,
		downloadSemaphore: downloadSemaphore,
		prefetcher:        newParentPrefetcher(groupCtx, group, downloader, downloadSemaphore, prefetchCapacity),
		nextOffsetBytes:   uint64(getHeaderSizeBytes(referenceFormat)),
		placedObjects:     map[object.LocalReference]struct{}{},
	}
	group.Go(func() error {
		return w.writeObjects(rootReference)
	})
	if err := group.Wait(); err != nil {
		return err
	}

	// The root object is always placed last. Its offset is therefore
	// implied, meaning that it doesn't need to be part of the index.
	w.index = w.index[:len(w.index)-1]

	if err := w.writeIndex(); err != nil {
		return util.StatusWrap(err, "Failed to write index")
	}
	if err := f.Sync(); err != nil {
		return util.StatusWrap(err, "Failed to synchronize objects and index")
	}
	h := header{
		indexEntryCount: uint64(len(w.index)),
		rootReference:   rootReference,
	}
	if _, err := f.WriteAt(h.marshal(), 0); err != nil {
		return util.StatusWrap(err, "Failed to write header")
	}
	if err := f.Sync(); err != nil {
		return util.StatusWrap(err, "Failed to synchronize header")
	}
	return nil
}

type indexEntry struct {
	reference   object.LocalReference
	offsetBytes uint64
}

// pendingParent is a parent object that still needs to be placed in the
// archive.
type pendingParent struct {
	reference object.LocalReference

	// The contents of the object. Only set once its children have
	// been placed, or have been pushed onto the stack above it.
	contents *object.Contents
}

type writer struct {
	context           context.Context
	group             *errgroup.Group
	file              WritableFile
	downloader        object.Downloader[object.LocalReference]
	downloadSemaphore *semaphore.Weighted

	// Parents that still need to be placed, with the one to process
	// next stored last. Expanded parents are followed by those of
	// their children that are parents.
	//
	// As children always have a lower height than their parents, and
	// siblings are processed by increasing height, a parent can't be
	// reachable from any of the ones following it, except for the
	// expanded parents by which it was placed on the stack. The
	// stack therefore never contains duplicates, and parents don't
	// get placed while they are waiting on the stack.
	stack []*pendingParent

	prefetcher *parentPrefetcher

	nextOffsetBytes uint64
	placedObjects   map[object.LocalReference]struct{}
	index           []indexEntry
}

// writeObjects writes all objects that are reachable from the root,
// children first.
func (w *writer) writeObjects(rootReference object.LocalReference) error {
	if rootReference.GetHeight() == 0 {
		return w.writeLeaf(rootReference)
	}
	w.stack = append(w.stack, &pendingParent{reference: rootReference})
	for len(w.stack) > 0 {
		p := w.stack[len(w.stack)-1]
		if p.contents == nil {
			if err := w.expandParent(p); err != nil {
				return err
			}
		} else {
			// All children have been placed.
			w.stack[len(w.stack)-1] = nil
			w.stack = w.stack[:len(w.stack)-1]
			if err := w.writeContents(p.contents, w.placeObject(p.reference)); err != nil {
				return err
			}
		}
	}
	return nil
}

// expandParent waits for the contents of the parent on top of the stack
// to become available. It then places all of its leaves, and pushes all
// of its other children onto the stack.
func (w *writer) expandParent(p *pendingParent) error {
	download := w.prefetcher.take(p.reference)
	defer download.cancel()
	select {
	case <-download.done:
	case <-w.context.Done():
		return util.StatusFromContext(w.context)
	}
	if download.err != nil {
		return util.StatusWrapf(download.err, "Failed to download object with reference %s", p.reference)
	}
	p.contents = download.contents

	var children []object.LocalReference
	for i := range p.contents.GetDegree() {
		child := p.contents.GetOutgoingReference(i)
		if _, ok := w.placedObjects[child]; !ok {
			children = append(children, child)
		}
	}
	slices.SortFunc(children, object.LocalReference.CompareByHeight)

	// Announce parents before writing leaves, as the latter may block.
	leavesCount := 0
	for leavesCount < len(children) && children[leavesCount].GetHeight() == 0 {
		leavesCount++
	}
	leaves, parents := children[:leavesCount], children[leavesCount:]
	w.prefetcher.prefetchNext(parents)
	for _, child := range leaves {
		if err := w.writeLeaf(child); err != nil {
			return err
		}
	}
	for _, child := range slices.Backward(parents) {
		w.stack = append(w.stack, &pendingParent{reference: child})
	}
	return nil
}

// writeLeaf places an object that has no children. As its size is known
// up front, downloading and writing it can be done in the background.
func (w *writer) writeLeaf(reference object.LocalReference) error {
	if err := util.AcquireSemaphore(w.context, w.downloadSemaphore, 1); err != nil {
		return err
	}
	offsetBytes := w.placeObject(reference)
	w.group.Go(func() error {
		defer w.downloadSemaphore.Release(1)
		contents, err := w.downloader.DownloadObject(w.context, reference)
		if err != nil {
			return util.StatusWrapf(err, "Failed to download object with reference %s", reference)
		}
		return w.writeContents(contents, offsetBytes)
	})
	return nil
}

// placeObject assigns the next available offset to an object.
func (w *writer) placeObject(reference object.LocalReference) uint64 {
	offsetBytes := w.nextOffsetBytes
	w.nextOffsetBytes += uint64(reference.GetSizeBytes())
	w.placedObjects[reference] = struct{}{}
	w.index = append(w.index, indexEntry{
		reference:   reference,
		offsetBytes: offsetBytes,
	})
	return offsetBytes
}

func (w *writer) writeContents(contents *object.Contents, offsetBytes uint64) error {
	if _, err := w.file.WriteAt(contents.GetFullData(), int64(offsetBytes)); err != nil {
		return util.StatusWrapf(err, "Failed to write object with reference %s", contents.LocalReference)
	}
	return nil
}

func (w *writer) writeIndex() error {
	slices.SortFunc(w.index, func(a, b indexEntry) int {
		return bytes.Compare(a.reference.GetRawReference(), b.reference.GetRawReference())
	})
	bw := bufio.NewWriter(io.NewOffsetWriter(w.file, int64(w.nextOffsetBytes)))
	for _, entry := range w.index {
		if _, err := bw.Write(entry.reference.GetRawReference()); err != nil {
			return err
		}
		if _, err := bw.Write(binary.LittleEndian.AppendUint64(nil, entry.offsetBytes)); err != nil {
			return err
		}
	}
	return bw.Flush()
}
