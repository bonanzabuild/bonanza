package dag

import (
	"context"

	"bonanza.build/pkg/storage/object"
)

type downloadingObjectContentsWalker struct {
	downloader object.Downloader[object.LocalReference]
	reference  object.LocalReference
}

// NewDownloadingObjectContentsWalker creates an ObjectContentsWalker
// that obtains the contents of an object and all of its children from
// an object.Downloader. Objects are only downloaded if the server
// requests them. This can be used to copy DAGs from one storage backend
// to another.
func NewDownloadingObjectContentsWalker(downloader object.Downloader[object.LocalReference], reference object.LocalReference) ObjectContentsWalker {
	return &downloadingObjectContentsWalker{
		downloader: downloader,
		reference:  reference,
	}
}

func (w *downloadingObjectContentsWalker) GetContents(ctx context.Context) (*object.Contents, []ObjectContentsWalker, error) {
	contents, err := w.downloader.DownloadObject(ctx, w.reference)
	if err != nil {
		return nil, nil, err
	}
	degree := contents.GetDegree()
	walkers := make([]ObjectContentsWalker, 0, degree)
	for i := range degree {
		walkers = append(walkers, NewDownloadingObjectContentsWalker(w.downloader, contents.GetOutgoingReference(i)))
	}
	return contents, walkers, nil
}

func (downloadingObjectContentsWalker) Discard() {}
