package build

import (
	"testing"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestOutcomesLoaderParseStoredBuild(t *testing.T) {
	loader := &outcomesLoader{referenceFormat: object.SHA256V1ReferenceFormat}
	newReference := func(hash string) model_core.Decodable[object.LocalReference] {
		return util.Must(model_core.NewDecodable(
			object.MustNewSHA256V1LocalReference(hash, 100, 0, 0, 0),
			[]byte("0123456789abcdef"),
		))
	}
	actionReference := newReference("185e3ff1d1d2c9fd0a5b27bf4c9fe3f3a1f5f4f2f1a4d8c2b6e0a9d7c5b3a191")
	outcomesReference := newReference("7ab6e0c1d7a9e5b9f9d0c8a3e2b1f4d6c5a7988b6e4d3c2f1a0b9c8d7e6f5a4b")
	action := model_core.DecodableLocalReferenceToString(actionReference)
	outcomes := model_core.DecodableLocalReferenceToString(outcomesReference)
	references := action + ":" + outcomes

	for argument, expectedName := range map[string]string{
		// Without a name, the reference of the results should
		// be used.
		references:                 outcomes,
		"556e569=" + references:    "556e569",
		"a=b, c:d=e=" + references: "a=b, c:d=e",
	} {
		build, err := loader.parseStoredBuild(argument)
		require.NoError(t, err)
		require.Equal(t, storedBuild{
			name:              expectedName,
			actionReference:   actionReference,
			outcomesReference: outcomesReference,
		}, build)
	}

	_, err := loader.parseStoredBuild("=" + references)
	testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Name is empty"), err)
	_, err = loader.parseStoredBuild("556e569=" + outcomes)
	testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Expected references of the action and results of the build, separated by \":\""), err)
	for _, argument := range []string{"", "556e569", "556e569=", ":" + outcomes, action + ":"} {
		_, err = loader.parseStoredBuild(argument)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
}
