package archive

import (
	"context"

	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/object/bar"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/semaphore"
)

// singleObjectAddingDownloader is a decorator for Downloader that makes
// a single additional object available.
type singleObjectAddingDownloader struct {
	object.Downloader[object.LocalReference]
	contents *object.Contents
}

func (d *singleObjectAddingDownloader) DownloadObject(ctx context.Context, reference object.LocalReference) (*object.Contents, error) {
	if reference == d.contents.LocalReference {
		return d.contents, nil
	}
	return d.Downloader.DownloadObject(ctx, reference)
}

// Export all DAGs listed in a manifest to an archive. The file must be
// empty. Exporting identical manifests yields identical files.
//
// The limit and semaphore have the same meaning as for bar.Write().
func Export(
	ctx context.Context,
	f bar.WritableFile,
	downloader object.Downloader[object.LocalReference],
	referenceFormat object.ReferenceFormat,
	manifest *Manifest,
	maximumParentsLimit object.Limit,
	downloadSemaphore *semaphore.Weighted,
) error {
	manifestContents, err := manifest.ToContents(referenceFormat)
	if err != nil {
		return err
	}
	if err := bar.Write(
		ctx,
		f,
		&singleObjectAddingDownloader{
			Downloader: downloader,
			contents:   manifestContents,
		},
		manifestContents.LocalReference,
		maximumParentsLimit,
		downloadSemaphore,
	); err != nil {
		return util.StatusWrap(err, "Failed to write archive")
	}
	return nil
}
