package analysis

import (
	"context"
	"fmt"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

func (baseComputer[TReference, TMetadata]) ComputeOciImageConfigValue(ctx context.Context, key model_analysis_pb.OciImageConfig_KeyView, e OciImageConfigEnvironment[TReference, TMetadata]) (PatchedOciImageConfigValue[TMetadata], error) {
	imageManifest := key.GetImageManifest()
	fileReader, gotFileReader := e.GetFileAccessParametersObject(&model_analysis_pb.FileAccessParameters_KeyBuilder{})
	manifestFile := e.GetHTTPFileContentsValue(getOCIFileContentsKey(imageManifest, "manifests", imageManifest.GetManifestSha256()))
	if !gotFileReader || !manifestFile.IsSet() {
		return PatchedOciImageConfigValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	manifestDescription := getOCIManifestDescription(imageManifest)
	manifest, err := readOCIImageManifest(ctx, fileReader, manifestFile, manifestDescription)
	if err != nil {
		return PatchedOciImageConfigValue[TMetadata]{}, err
	}
	if manifest.Config == nil {
		return PatchedOciImageConfigValue[TMetadata]{}, fmt.Errorf("%s does not refer to a configuration", manifestDescription)
	}
	configSHA256, err := manifest.Config.getSHA256()
	if err != nil {
		return PatchedOciImageConfigValue[TMetadata]{}, fmt.Errorf("%s: configuration: %w", manifestDescription, err)
	}

	configFile := e.GetHTTPFileContentsValue(getOCIFileContentsKey(imageManifest, "blobs", configSHA256))
	if !configFile.IsSet() {
		return PatchedOciImageConfigValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	var config ociPlatform
	if err := readOCIJSON(ctx, fileReader, configFile, "configuration of "+manifestDescription, &config); err != nil {
		return PatchedOciImageConfigValue[TMetadata]{}, err
	}
	return model_core.NewSimplePatchedMessage[TMetadata](
		(&model_analysis_pb.OciImageConfig_ValueBuilder{}).
			SetPlatform(config.build()),
	), nil
}

// OciImageConfigEnvironmentForTesting is used to generate mocks for
// testing ComputeOciImageConfigValue().
type OciImageConfigEnvironmentForTesting OciImageConfigEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
