package archive

import (
	"context"

	"bonanza.build/pkg/storage/dag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/object/bar"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/errgroup"
)

// Import all DAGs contained in an archive that was created using
// Export(), and create the tags that reference them. The manifest
// itself is not uploaded. At most maximumConcurrentDAGs are uploaded at
// the same time.
func Import(
	ctx context.Context,
	reader *bar.Reader,
	uploader dag.Uploader[struct{}, object.LocalReference],
	maximumConcurrentDAGs int,
) error {
	manifestContents, err := reader.DownloadObject(ctx, reader.GetRootReference())
	if err != nil {
		return util.StatusWrap(err, "Failed to read manifest")
	}
	manifest, err := NewManifestFromContents(manifestContents)
	if err != nil {
		return util.StatusWrap(err, "Invalid manifest")
	}

	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(maximumConcurrentDAGs)
	for _, t := range manifest.Tags {
		group.Go(func() error {
			if err := uploader.UploadTaggedDAG(
				groupCtx,
				struct{}{},
				t.Key,
				t.SignedValue,
				dag.NewDownloadingObjectContentsWalker(reader, t.SignedValue.GetValue().Reference),
			); err != nil {
				return util.StatusWrapf(err, "Failed to upload tag with key hash %x", t.Key.Hash)
			}
			return nil
		})
	}
	for _, root := range manifest.UntaggedRoots {
		group.Go(func() error {
			if err := uploader.UploadDAG(
				groupCtx,
				root,
				dag.NewDownloadingObjectContentsWalker(reader, root),
			); err != nil {
				return util.StatusWrapf(err, "Failed to upload DAG with root reference %s", root)
			}
			return nil
		})
	}
	return group.Wait()
}
