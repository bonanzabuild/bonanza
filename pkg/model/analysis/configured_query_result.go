package analysis

import (
	"context"
	"errors"
	"fmt"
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
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"
)

type configuredQueryEntry[TReference any] struct {
	label                  label.CanonicalLabel
	configurationComponent string
	configurationReference model_core.Message[model_core_pb.DecodableReferenceView, TReference]
	target                 resolvedQueryTarget[TReference]
	defaultInfoFiles       model_core.Message[model_starlark_pb.DepsetView, TReference]
}

// getDefaultInfoFilesFromFields extracts the DefaultInfo.files depset
// from a TargetProvider value's struct fields, returning an empty
// message if DefaultInfo or its "files" field is absent.
func getDefaultInfoFilesFromFields[TReference object.BasicReference](
	ctx context.Context,
	valueReaders *model_starlark.ValueReaders[TReference],
	defaultInfoFields model_core.Message[model_starlark_pb.Struct_FieldsView, TReference],
) (model_core.Message[model_starlark_pb.DepsetView, TReference], error) {
	if !defaultInfoFields.Message.IsSet() {
		return model_core.Message[model_starlark_pb.DepsetView, TReference]{}, nil
	}
	keys := defaultInfoFields.Message.GetKeys()
	if _, ok := sort.Find(
		keys.Len(),
		func(i int) int { return strings.Compare("files", keys.At(i)) },
	); !ok {
		return model_core.Message[model_starlark_pb.DepsetView, TReference]{}, nil
	}
	value, err := model_starlark.GetStructFieldValue(ctx, valueReaders.ListView, defaultInfoFields, "files")
	if err != nil {
		return model_core.Message[model_starlark_pb.DepsetView, TReference]{}, fmt.Errorf("field \"files\" of DefaultInfo: %w", err)
	}
	depset := value.Message.GetDepset()
	if !depset.IsSet() {
		return model_core.Message[model_starlark_pb.DepsetView, TReference]{}, errors.New("field \"files\" of DefaultInfo is not a depset")
	}
	return model_core.Nested(value, depset), nil
}

func (c *baseComputer[TReference, TMetadata]) ComputeConfiguredQueryResultValue(ctx context.Context, key model_analysis_pb.ConfiguredQueryResult_KeyView, e ConfiguredQueryResultEnvironment[TReference, TMetadata]) (PatchedConfiguredQueryResultValue[TMetadata], error) {
	definitionDetail := key.GetDefinitionDetail()
	switch definitionDetail {
	case model_analysis_pb.QueryTarget_NONE, model_analysis_pb.QueryTarget_KIND, model_analysis_pb.QueryTarget_FULL:
	default:
		return PatchedConfiguredQueryResultValue[TMetadata]{}, errors.New("unknown target definition detail")
	}
	includeFiles := key.GetIncludeFiles()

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

	var entries []configuredQueryEntry[TReference]
	seenEntries := map[string]struct{}{}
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

		if !gotTargetLabels {
			continue
		}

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

			// Request target definition, incoming edge transition,
			// and (when requested) DefaultInfo in parallel before
			// checking for missing dependencies.
			targetMissing := false
			resolvedTarget, err := resolveQueryTarget(e, resolvedLabelStr, definitionDetail)
			if err != nil {
				if !errors.Is(err, evaluation.ErrMissingDependency) {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("target %#v: %w", resolvedLabelStr, err)
				}
				targetMissing = true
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
			if !incomingEdgeTransition.IsSet() {
				targetMissing = true
			}

			var defaultInfoProvider model_core.Message[model_analysis_pb.TargetProvider_ValueView, TReference]
			if includeFiles {
				defaultInfoProvider = e.GetTargetProviderValue(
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
				if !defaultInfoProvider.IsSet() {
					targetMissing = true
				}
			}

			if targetMissing {
				missingDependencies = true
				continue
			}

			outputConfigurationReference := model_core.Nested(
				incomingEdgeTransition,
				incomingEdgeTransition.Message.GetOutputConfigurationReference(),
			)
			configurationComponent, err := model_starlark.ConfigurationReferenceToComponent(outputConfigurationReference)
			if err != nil {
				return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("target %#v: failed to identify configuration: %w", resolvedLabelStr, err)
			}

			var defaultInfoFiles model_core.Message[model_starlark_pb.DepsetView, TReference]
			if includeFiles {
				defaultInfoFiles, err = getDefaultInfoFilesFromFields(
					ctx,
					valueReaders,
					model_core.Nested(defaultInfoProvider, defaultInfoProvider.Message.GetFields()),
				)
				if err != nil {
					return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("target %#v: %w", resolvedLabelStr, err)
				}
			}

			dedupKey := resolvedLabelStr + "\x00" + configurationComponent
			if _, ok := seenEntries[dedupKey]; ok {
				continue
			}
			seenEntries[dedupKey] = struct{}{}
			entries = append(entries, configuredQueryEntry[TReference]{
				label:                  resolvedLabel,
				configurationComponent: configurationComponent,
				configurationReference: outputConfigurationReference,
				target:                 resolvedTarget,
				defaultInfoFiles:       defaultInfoFiles,
			})
		}
		if iterErr != nil {
			if !errors.Is(iterErr, evaluation.ErrMissingDependency) {
				return PatchedConfiguredQueryResultValue[TMetadata]{}, fmt.Errorf("failed to expand query: %w", iterErr)
			}
			missingDependencies = true
		}
	}

	if missingDependencies {
		return PatchedConfiguredQueryResultValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	slices.SortFunc(entries, func(a, b configuredQueryEntry[TReference]) int {
		if cmp := a.label.Compare(b.label); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.configurationComponent, b.configurationComponent)
	})

	targetsBuilder := btree.NewBuilder(
		ctx,
		c.btreeOptions(e, analysisEncoders),
		btree.Summarizer[model_analysis_pb.ConfiguredQueryTargetView, wellknown.EmptyView, struct{}](btree.NoSummarizer[model_analysis_pb.ConfiguredQueryTargetView]{}),
	)
	defer targetsBuilder.Discard()
	for i := range entries {
		entry := &entries[i]
		leaf := model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) protorecord.Built[model_analysis_pb.ConfiguredQueryTargetView] {
			builder := (&model_analysis_pb.ConfiguredQueryTargetBuilder{}).
				SetTarget(buildQueryTarget(e, &entry.target).Merge(patcher).Build())
			if entry.configurationReference.Message.IsSet() {
				builder.SetConfigurationReference(model_core.Patch(e, entry.configurationReference).Merge(patcher))
			}
			if entry.defaultInfoFiles.Message.IsSet() {
				builder.SetDefaultInfoFiles(model_core.Patch(e, entry.defaultInfoFiles).Merge(patcher))
			}
			return builder.Build()
		})
		if err := targetsBuilder.PushLeaf(leaf, struct{}{}); err != nil {
			return PatchedConfiguredQueryResultValue[TMetadata]{}, err
		}
	}
	targetList, err := targetsBuilder.FinalizeList()
	if err != nil {
		return PatchedConfiguredQueryResultValue[TMetadata]{}, err
	}

	value := (&model_analysis_pb.ConfiguredQueryResult_ValueBuilder{}).
		SetTargets(btree.BuildAll(targetList.Message))
	return model_core.NewPatchedMessage(value, targetList.Patcher), nil
}

// ConfiguredQueryResultEnvironmentForTesting is used to generate mocks
// for testing ComputeConfiguredQueryResultValue().
type ConfiguredQueryResultEnvironmentForTesting ConfiguredQueryResultEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
