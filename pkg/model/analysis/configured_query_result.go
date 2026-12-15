package analysis

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/evaluation"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"
)

type configuredQueryTarget struct {
	label         label.CanonicalLabel
	kind          string
	configuration string
}

type configuredQueryConfigurationResult struct {
	targets map[string]configuredQueryTarget
	files   map[string]struct{}
}

// addDefaultInfoFiles adds the paths of the files in DefaultInfo.files
// to files.
func addDefaultInfoFiles[TReference object.BasicReference](
	ctx context.Context,
	valueReaders *model_starlark.ValueReaders[TReference],
	defaultInfoFields model_core.Message[model_starlark_pb.Struct_FieldsView, TReference],
	files map[string]struct{},
) error {
	if !defaultInfoFields.Message.IsSet() {
		return nil
	}
	keys := defaultInfoFields.Message.GetKeys()
	if _, ok := sort.Find(
		keys.Len(),
		func(i int) int { return strings.Compare("files", keys.At(i)) },
	); !ok {
		return nil
	}
	value, err := model_starlark.GetStructFieldValue(ctx, valueReaders.ListView, defaultInfoFields, "files")
	if err != nil {
		return fmt.Errorf("field \"files\" of DefaultInfo: %w", err)
	}
	if !value.Message.GetDepset().IsSet() {
		return errors.New("field \"files\" of DefaultInfo is not a depset")
	}
	depset := model_core.Nested(value, value.Message.GetDepset())
	var errIter error
	for element := range model_starlark.AllListLeafElementsSkippingDuplicateParents(
		ctx,
		valueReaders.ListView,
		model_core.Nested(depset, depset.Message.GetElements()),
		map[model_core.Decodable[object.LocalReference]]struct{}{},
		&errIter,
	) {
		fileView := element.Message.GetFile()
		if !fileView.IsSet() {
			return errors.New("field \"files\" of DefaultInfo contains an element that is not a File")
		}
		filePath, err := model_starlark.FileGetInputRootPath(model_core.Nested(element, fileView), nil)
		if err != nil {
			return err
		}
		files[filePath] = struct{}{}
	}
	return errIter
}

func (c *baseComputer[TReference, TMetadata]) ComputeConfiguredQueryResultValue(ctx context.Context, key model_analysis_pb.ConfiguredQueryResult_KeyView, e ConfiguredQueryResultEnvironment[TReference, TMetadata]) (PatchedConfiguredQueryResultValue[TMetadata], error) {
	analysisEncoders, gotAnalysisEncoders := getAnalysisEncoders(e)
	starlarkValueEncoders, gotStarlarkValueEncoders := getStarlarkValueEncoders(e)
	rootModuleValue := e.GetRootModuleValue(&model_analysis_pb.RootModule_KeyBuilder{})
	allBuiltinsModulesNames := e.GetBuiltinsModuleNamesValue(&model_analysis_pb.BuiltinsModuleNames_KeyBuilder{})
	if !rootModuleValue.IsSet() || !allBuiltinsModulesNames.IsSet() || !gotAnalysisEncoders || !gotStarlarkValueEncoders {
		return PatchedConfiguredQueryResultValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	analysisReaders := &analysisEncoders.Readers
	valueReaders := &starlarkValueEncoders.Readers

	rootModuleName := rootModuleValue.Message.GetRootModuleName()
	rootModule, err := label.NewModule(rootModuleName)
	if err != nil {
		return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("invalid root module name %#v: %w", rootModuleName, err)
	}
	rootRepo := rootModule.ToModuleInstance(nil).GetBareCanonicalRepo()
	rootPackage := rootRepo.GetRootPackage()

	thread, err := c.newStarlarkThread(ctx, e, starlarkValueEncoders, allBuiltinsModulesNames.Message.GetBuiltinsModuleNames().ToSlice())
	if err != nil {
		return PatchedConfiguredQueryResultValue[TMetadata]{}, err
	}

	missingDependencies := false
	canonicalQuery, err := parseRootModuleQuery(e, key.GetQuery())
	gotCanonicalQuery := err == nil
	if !gotCanonicalQuery {
		if !errors.Is(err, evaluation.ErrMissingDependency) {
			return PatchedConfiguredQueryResultValue[TMetadata]{}, err
		}
		missingDependencies = true
	}

	var targetLabels model_core.Message[protorecord.RepeatedMessage[model_analysis_pb.TargetLabelListView], TReference]
	gotTargetLabels := false
	if gotCanonicalQuery {
		queryExpansion := e.GetQueryExpansionValue(newQueryExpansionKey(canonicalQuery, key.GetIncludeImplicitDeps()))
		if queryExpansion.IsSet() {
			targetLabels = model_core.Nested(queryExpansion, queryExpansion.Message.GetTargetLabels())
			gotTargetLabels = true
		} else {
			missingDependencies = true
		}
	}

	configurations := make([]configuredQueryConfigurationResult, 0, key.GetConfigurations().Len())
	for i, configuration := range key.GetConfigurations().All() {
		targetPlatformConfigurationReference, err := c.createInitialConfiguration(ctx, e, analysisEncoders, starlarkValueEncoders, thread, rootPackage, configuration)
		if err != nil {
			if !errors.Is(err, evaluation.ErrMissingDependency) {
				return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("failed to create initial configuration for configuration at index %d: %w", i, err)
			}
			missingDependencies = true
			continue
		}
		configurationReference := model_core.Unpatch(
			e,
			model_core.BuildPatched(targetPlatformConfigurationReference),
		).Decay()

		result := configuredQueryConfigurationResult{
			targets: map[string]configuredQueryTarget{},
			files:   map[string]struct{}{},
		}
		if gotTargetLabels {
			var iterErr error
			for canonicalTargetLabel := range c.allTargetLabels(ctx, analysisReaders, targetLabels, &iterErr) {
				visibleTargetValue := e.GetVisibleTargetValue(
					model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.VisibleTarget_KeyBuilder {
						return (&model_analysis_pb.VisibleTarget_KeyBuilder{}).
							SetFromPackage(canonicalTargetLabel.GetCanonicalPackage().String()).
							SetToLabel(canonicalTargetLabel.String()).
							SetConfigurationReference(model_core.Patch(e, configurationReference).Merge(patcher))
					}),
				)
				if !visibleTargetValue.IsSet() {
					missingDependencies = true
					continue
				}
				resolvedLabelStr := visibleTargetValue.Message.GetLabel()
				resolvedLabel, err := label.NewCanonicalLabel(resolvedLabelStr)
				if err != nil {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("invalid resolved label %#v: %w", resolvedLabelStr, err)
				}

				targetValue := e.GetTargetValue((&model_analysis_pb.Target_KeyBuilder{}).SetLabel(resolvedLabelStr))
				if !targetValue.IsSet() {
					missingDependencies = true
					continue
				}
				if !targetValue.Message.GetDefinition().IsSet() {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("target %#v does not exist", resolvedLabelStr)
				}
				kind, err := model_starlark.GetTargetKind(targetValue.Message.GetDefinition())
				if err != nil {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("target %#v: %w", resolvedLabelStr, err)
				}

				patchedConfigurationReference := model_core.Patch(e, configurationReference)
				incomingEdgeTransition := e.GetTargetIncomingEdgeTransitionValue(
					model_core.NewPatchedMessage(
						(&model_analysis_pb.TargetIncomingEdgeTransition_KeyBuilder{}).
							SetLabel(resolvedLabelStr).
							SetConfigurationReference(patchedConfigurationReference.Message),
						patchedConfigurationReference.Patcher,
					),
				)
				defaultInfoProvider := e.GetTargetProviderValue(
					model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.TargetProvider_KeyBuilder {
						return (&model_analysis_pb.TargetProvider_KeyBuilder{}).
							SetLabel(resolvedLabelStr).
							SetVariant(newTargetVariant(
								patcher, e, model_core.Patch(e, configurationReference).Merge(patcher),
								model_core.Message[[]model_starlark_pb.AppliedAspectView, TReference]{},
							).Build()).
							SetProviderIdentifier(defaultInfoProviderIdentifier.String())
					}),
				)
				if !incomingEdgeTransition.IsSet() || !defaultInfoProvider.IsSet() {
					missingDependencies = true
					continue
				}
				configurationIdentifier, err := model_starlark.ConfigurationReferenceToComponent(
					model_core.Nested(incomingEdgeTransition, incomingEdgeTransition.Message.GetOutputConfigurationReference()),
				)
				if err != nil {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("target %#v: failed to identify configuration: %w", resolvedLabelStr, err)
				}
				if err := addDefaultInfoFiles(ctx, valueReaders, model_core.Nested(defaultInfoProvider, defaultInfoProvider.Message.GetFields()), result.files); err != nil {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("target %#v: %w", resolvedLabelStr, err)
				}

				key := resolvedLabelStr + "\x00" + configurationIdentifier
				result.targets[key] = configuredQueryTarget{
					label:         resolvedLabel,
					kind:          kind,
					configuration: configurationIdentifier,
				}
			}
			if iterErr != nil {
				if !errors.Is(iterErr, evaluation.ErrMissingDependency) {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("failed to expand query: %w", iterErr)
				}
				missingDependencies = true
			}
		}
		configurations = append(configurations, result)
	}

	if missingDependencies {
		return PatchedConfiguredQueryResultValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	// Build a single B-tree of all configured targets, sorted by
	// canonical label and configuration identifier.
	var targets []configuredQueryTarget
	targetKeys := map[string]struct{}{}
	for _, configuration := range configurations {
		for _, target := range configuration.targets {
			if _, ok := targetKeys[target.label.String()+"\x00"+target.configuration]; ok {
				continue
			}
			targetKeys[target.label.String()+"\x00"+target.configuration] = struct{}{}
			targets = append(targets, target)
		}
	}
	slices.SortFunc(targets, func(a, b configuredQueryTarget) int {
		if cmp := a.label.Compare(b.label); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.configuration, b.configuration)
	})

	targetsBuilder := btree.NewBuilder(
		ctx,
		c.btreeOptions(e, analysisEncoders),
		btree.Summarizer[model_analysis_pb.ConfiguredQueryTargetView, wellknown.EmptyView, struct{}](btree.NoSummarizer[model_analysis_pb.ConfiguredQueryTargetView]{}),
	)
	defer targetsBuilder.Discard()
	for _, target := range targets {
		if err := targetsBuilder.PushLeaf(
			model_core.NewSimplePatchedMessage[TMetadata](
				(&model_analysis_pb.ConfiguredQueryTargetBuilder{}).
					SetLabel(target.label.String()).
					SetKind(target.kind).
					SetConfiguration(target.configuration).
					Build(),
			),
			struct{}{},
		); err != nil {
			return PatchedConfiguredQueryResultValue[TMetadata]{}, err
		}
	}
	targetList, err := targetsBuilder.FinalizeList()
	if err != nil {
		return PatchedConfiguredQueryResultValue[TMetadata]{}, err
	}

	// Collect the unique file paths of all configurations.
	allFiles := map[string]struct{}{}
	for _, configuration := range configurations {
		for file := range configuration.files {
			allFiles[file] = struct{}{}
		}
	}
	filesBuilder := btree.NewBuilder(
		ctx,
		c.btreeOptions(e, analysisEncoders),
		btree.Summarizer[wellknown.StringValueView, wellknown.EmptyView, struct{}](btree.NoSummarizer[wellknown.StringValueView]{}),
	)
	defer filesBuilder.Discard()
	for _, file := range slices.Sorted(maps.Keys(allFiles)) {
		if err := filesBuilder.PushLeaf(
			model_core.NewSimplePatchedMessage[TMetadata](
				(&wellknown.StringValueBuilder{}).SetValue(file).Build(),
			),
			struct{}{},
		); err != nil {
			targetList.Discard()
			return PatchedConfiguredQueryResultValue[TMetadata]{}, err
		}
	}
	fileList, err := filesBuilder.FinalizeList()
	if err != nil {
		targetList.Discard()
		return PatchedConfiguredQueryResultValue[TMetadata]{}, err
	}

	value := (&model_analysis_pb.ConfiguredQueryResult_ValueBuilder{}).
		SetTargets(btree.BuildAll(targetList.Message)).
		SetFiles(btree.BuildAll(fileList.Message))
	targetList.Patcher.Merge(fileList.Patcher)
	return model_core.NewPatchedMessage(value, targetList.Patcher), nil
}

// ConfiguredQueryResultEnvironmentForTesting is used to generate mocks
// for testing ComputeConfiguredQueryResultValue().
type ConfiguredQueryResultEnvironmentForTesting ConfiguredQueryResultEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
