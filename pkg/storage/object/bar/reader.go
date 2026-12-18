package bar

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"

	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Reader of archives. It implements object.Downloader, meaning that it
// can be used to access the objects contained in the archive.
type Reader struct {
	r                   io.ReaderAt
	referenceFormat     object.ReferenceFormat
	rootContents        *object.Contents
	rootOffsetBytes     uint64
	indexOffsetBytes    uint64
	indexEntryCount     uint64
	indexEntrySizeBytes int
}

var _ object.Downloader[object.LocalReference] = (*Reader)(nil)

// NewReader creates a Reader for an archive that is stored in a file of
// a given size. It only validates the header and the root object. Other
// objects are validated when they are accessed.
func NewReader(r io.ReaderAt, sizeBytes int64) (*Reader, error) {
	var start [headerRootReferenceOffset]byte
	if err := readFullAt(r, start[:], 0); err != nil {
		return nil, util.StatusWrap(err, "Failed to read header")
	}
	referenceFormat, err := unmarshalReferenceFormat(&start)
	if err != nil {
		return nil, err
	}
	rawRootReference := make([]byte, referenceFormat.GetReferenceSizeBytes())
	if err := readFullAt(r, rawRootReference, headerRootReferenceOffset); err != nil {
		return nil, util.StatusWrap(err, "Failed to read root reference")
	}
	rootReference, err := referenceFormat.NewLocalReference(rawRootReference)
	if err != nil {
		return nil, util.StatusWrap(err, "Invalid root reference")
	}

	// The index is stored at the end of the file. Its position
	// follows from the number of entries.
	indexEntryCount := binary.LittleEndian.Uint64(start[headerIndexEntryCountOffset:])
	headerSizeBytes := getHeaderSizeBytes(referenceFormat)
	indexEntrySizeBytes := getIndexEntrySizeBytes(referenceFormat)
	minimumSizeBytes := int64(headerSizeBytes) + int64(rootReference.GetSizeBytes())
	if sizeBytes < minimumSizeBytes {
		return nil, status.Errorf(codes.InvalidArgument, "File is %d bytes in size, while at least %d bytes are needed to hold the header and root object", sizeBytes, minimumSizeBytes)
	}
	if maximumIndexEntryCount := uint64(sizeBytes-minimumSizeBytes) / uint64(indexEntrySizeBytes); indexEntryCount > maximumIndexEntryCount {
		return nil, status.Errorf(codes.InvalidArgument, "Archive claims to have an index with %d entries, while a file of %d bytes can contain at most %d", indexEntryCount, sizeBytes, maximumIndexEntryCount)
	}
	indexOffsetBytes := uint64(sizeBytes) - indexEntryCount*uint64(indexEntrySizeBytes)

	// The root object is stored right before the index. As the
	// position of the index depends on the size of the file, reading
	// it also detects files that are truncated, or have trailing
	// data.
	rootOffsetBytes := indexOffsetBytes - uint64(rootReference.GetSizeBytes())
	rootContents, err := readObject(r, rootReference, rootOffsetBytes)
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to read root object, which may be caused by the file being truncated")
	}
	return &Reader{
		r:                   r,
		referenceFormat:     referenceFormat,
		rootContents:        rootContents,
		rootOffsetBytes:     rootOffsetBytes,
		indexOffsetBytes:    indexOffsetBytes,
		indexEntryCount:     indexEntryCount,
		indexEntrySizeBytes: indexEntrySizeBytes,
	}, nil
}

// GetRootReference returns the reference of the object from which all
// other objects in the archive are reachable.
func (r *Reader) GetRootReference() object.LocalReference {
	return r.rootContents.LocalReference
}

// getObjectOffsetBytes performs a binary search on the index, returning
// the offset at which an object other than the root is stored.
func (r *Reader) getObjectOffsetBytes(reference object.LocalReference) (uint64, error) {
	rawReference := reference.GetRawReference()
	entry := make([]byte, r.indexEntrySizeBytes)
	low, high := uint64(0), r.indexEntryCount
	for low < high {
		middle := low + (high-low)/2
		if err := readFullAt(r.r, entry, int64(r.indexOffsetBytes+middle*uint64(r.indexEntrySizeBytes))); err != nil {
			return 0, util.StatusWrapf(err, "Failed to read index entry %d", middle)
		}
		entryRawReference, entryOffset := entry[:len(rawReference)], entry[len(rawReference):]
		if cmp := bytes.Compare(entryRawReference, rawReference); cmp < 0 {
			low = middle + 1
		} else if cmp > 0 {
			high = middle
		} else {
			offsetBytes := binary.LittleEndian.Uint64(entryOffset)
			if minimum, sizeBytes := uint64(getHeaderSizeBytes(r.referenceFormat)), uint64(reference.GetSizeBytes()); offsetBytes < minimum || offsetBytes > r.rootOffsetBytes || r.rootOffsetBytes-offsetBytes < sizeBytes {
				return 0, status.Errorf(codes.DataLoss, "Index entry %d has offset %d, which lies outside the part of the archive that holds objects other than the root", middle, offsetBytes)
			}
			return offsetBytes, nil
		}
	}
	return 0, status.Errorf(codes.NotFound, "Object with reference %s is not present in the archive", reference)
}

// DownloadObject reads a single object from the archive.
func (r *Reader) DownloadObject(ctx context.Context, reference object.LocalReference) (*object.Contents, error) {
	if reference == r.rootContents.LocalReference {
		return r.rootContents, nil
	}
	offsetBytes, err := r.getObjectOffsetBytes(reference)
	if err != nil {
		return nil, err
	}
	return readObject(r.r, reference, offsetBytes)
}

// readObject reads an object at a given offset, and validates its
// contents.
func readObject(r io.ReaderAt, reference object.LocalReference, offsetBytes uint64) (*object.Contents, error) {
	data := make([]byte, reference.GetSizeBytes())
	if err := readFullAt(r, data, int64(offsetBytes)); err != nil {
		return nil, util.StatusWrapf(err, "Failed to read object with reference %s", reference)
	}
	contents, err := object.NewContentsFromFullData(reference, data)
	if err != nil {
		return nil, util.StatusWrapfWithCode(err, codes.DataLoss, "Object with reference %s is corrupted", reference)
	}
	return contents, nil
}

// readFullAt reads data at a given offset, treating any short read as
// an error. Implementations of io.ReaderAt are permitted to return
// io.EOF if the read ends exactly at the end of the file.
func readFullAt(r io.ReaderAt, p []byte, offsetBytes int64) error {
	n, err := r.ReadAt(p, offsetBytes)
	if n == len(p) {
		return nil
	}
	if err == io.EOF {
		return status.Error(codes.InvalidArgument, "Unexpected end of file")
	}
	return err
}
