package analysis

import (
	"context"
	"fmt"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	"bonanza.build/pkg/label"
	"bonanza.build/pkg/model/chunking"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	model_encoding "bonanza.build/pkg/model/encoding"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

// repoNameListReader reads objects containing lists of repo names
// directly out of references. It counts the number of reads.
type repoNameListReader struct {
	reads int
}

func (r *repoNameListReader) ReadObject(ctx context.Context, reference model_core.Decodable[model_core.CreatedObjectTree]) (model_core.Message[list_pb.ListView[model_analysis_pb.RepoNameListView], model_core.CreatedObjectTree], error) {
	r.reads++
	list, err := model_core.NewViewUnmarshaler[list_pb.ListView[model_analysis_pb.RepoNameListView]]().Unmarshal(reference.Value.Contents.GetPayload(), reference.Value.Contents.GetDegree())
	return model_core.NewMessage(list, object.OutgoingReferencesList[model_core.CreatedObjectTree](reference.Value.Metadata)), err
}

func (*repoNameListReader) GetDecodingParametersSizeBytes() int {
	return 0
}

// transitiveReposEnvironment is an implementation of
// ConfiguredTargetEnvironment that only returns the values that are
// needed to collect transitive repos.
type transitiveReposEnvironment struct {
	ConfiguredTargetEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]

	incomingEdgeTransitions map[string]bool
	transitiveRepos         map[string][]string
	targetProviders         map[string][]string
}

func (transitiveReposEnvironment) CaptureExistingObject(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
	return reference
}

func (e transitiveReposEnvironment) GetTargetIncomingEdgeTransitionValue(key model_core.PatchedMessage[*model_analysis_pb.TargetIncomingEdgeTransition_KeyBuilder, model_core.CreatedObjectTree]) model_core.Message[model_analysis_pb.TargetIncomingEdgeTransition_ValueView, model_core.CreatedObjectTree] {
	if !e.incomingEdgeTransitions[key.Message.GetLabel()] {
		return model_core.Message[model_analysis_pb.TargetIncomingEdgeTransition_ValueView, model_core.CreatedObjectTree]{}
	}
	return testMessageBuilderView[model_analysis_pb.TargetIncomingEdgeTransition_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](&model_analysis_pb.TargetIncomingEdgeTransition_ValueBuilder{}))
}

func (e transitiveReposEnvironment) GetTargetTransitiveReposValue(key model_core.PatchedMessage[*model_analysis_pb.TargetTransitiveRepos_KeyBuilder, model_core.CreatedObjectTree]) model_core.Message[model_analysis_pb.TargetTransitiveRepos_ValueView, model_core.CreatedObjectTree] {
	repoNames, ok := e.transitiveRepos[builderToView[model_analysis_pb.TargetTransitiveRepos_KeyView](key.Message).GetTarget().GetLabel()]
	if !ok {
		return model_core.Message[model_analysis_pb.TargetTransitiveRepos_ValueView, model_core.CreatedObjectTree]{}
	}
	return testMessageBuilderView[model_analysis_pb.TargetTransitiveRepos_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
		(&model_analysis_pb.TargetTransitiveRepos_ValueBuilder{}).SetTransitiveRepos(newTestInlineRepoNameList(repoNames)),
	))
}

func (e transitiveReposEnvironment) GetTargetProvidersValue(key model_core.PatchedMessage[*model_analysis_pb.TargetProviders_KeyBuilder, model_core.CreatedObjectTree]) model_core.Message[model_analysis_pb.TargetProviders_ValueView, model_core.CreatedObjectTree] {
	repoNames, ok := e.targetProviders[builderToView[model_analysis_pb.TargetProviders_KeyView](key.Message).GetTarget().GetLabel()]
	if !ok {
		return model_core.Message[model_analysis_pb.TargetProviders_ValueView, model_core.CreatedObjectTree]{}
	}
	return testMessageBuilderView[model_analysis_pb.TargetProviders_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
		(&model_analysis_pb.TargetProviders_ValueBuilder{}).
			SetAnalyzedTarget((&model_analysis_pb.AnalyzedTargetBuilder{}).
				SetTransitiveRepos(newTestInlineRepoNameList(repoNames)).Build()),
	))
}

func newTestInlineRepoNameList(repoNames []string) protorecord.Built[protorecord.RepeatedMessage[model_analysis_pb.RepoNameListView]] {
	nodes := make([]protorecord.Built[model_analysis_pb.RepoNameListView], 0, len(repoNames))
	for _, repoName := range repoNames {
		nodes = append(nodes, (&model_analysis_pb.RepoNameListBuilder{}).SetLeaf(wellknown.NewStringValue(repoName)).Build())
	}
	return protorecord.BuildRepeatedMessage(nodes...)
}

func TestTransitiveRepoLists(t *testing.T) {
	ctx := context.Background()
	c := &baseComputer[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
		referenceFormat:    object.SHA256V1ReferenceFormat,
		chunkingParameters: util.Must(chunking.NewParameters(1024, 8*1024, object.SHA256V1ReferenceFormat)),
	}
	reader := &repoNameListReader{}
	analysisEncoders := &Encoders[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
		Readers: Readers[model_core.CreatedObjectTree]{
			RepoName: reader,
		},
		Creators: Creators[model_core.CreatedObjectTree]{
			RepoName: model_core.NewDeterministicMessageObjectCreator[model_core.CreatedObjectTree, list_pb.ListView[model_analysis_pb.RepoNameListView]](
				object.SHA256V1ReferenceFormat,
				model_encoding.NewChainedDeterministicBinaryEncoder(nil),
			),
		},
	}
	capturer := model_core.CreatedObjectCapturerFunc[model_core.CreatedObjectTree](
		func(ctx context.Context, createdObject model_core.CreatedObject[model_core.CreatedObjectTree]) (model_core.CreatedObjectTree, error) {
			return model_core.CreatedObjectTree(createdObject), nil
		},
	)

	type repoNameList = model_core.Message[protorecord.RepeatedMessage[model_analysis_pb.RepoNameListView], model_core.CreatedObjectTree]
	newInlineList := func(repoNames ...string) repoNameList {
		return model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			builderToView[model_analysis_pb.AnalyzedTargetView](
				(&model_analysis_pb.AnalyzedTargetBuilder{}).SetTransitiveRepos(newTestInlineRepoNameList(repoNames)),
			).GetTransitiveRepos(),
		)
	}
	merge := func(t *testing.T, lists ...repoNameList) repoNameList {
		var l transitiveRepoLists[model_core.CreatedObjectTree]
		for _, list := range lists {
			l.add(list)
		}
		merged, err := c.mergeTransitiveRepoLists(ctx, capturer, analysisEncoders, &l)
		require.NoError(t, err)
		_, metadata := merged.Patcher.SortAndSetReferences()
		return model_core.NewMessage(
			builderToView[model_analysis_pb.AnalyzedTargetView](
				(&model_analysis_pb.AnalyzedTargetBuilder{}).SetTransitiveRepos(merged.Message),
			).GetTransitiveRepos(),
			object.OutgoingReferencesList[model_core.CreatedObjectTree](metadata),
		)
	}
	getRepoNames := func(t *testing.T, list repoNameList) []string {
		var repoNames []string
		var errIter error
		for leaf := range btree.AllLeaves(ctx, reader, list, &errIter) {
			repoNames = append(repoNames, leaf.Message.GetValue())
		}
		require.NoError(t, errIter)
		return repoNames
	}

	t.Run("Empty", func(t *testing.T) {
		require.True(t, merge(t, newInlineList()).Message.IsEmpty())
	})

	t.Run("SingleRepo", func(t *testing.T) {
		require.Equal(
			t,
			[]string{"gazelle++abcdef+go_deps+org_golang_x_lint"},
			getRepoNames(t, newSingleRepoNameList[model_core.CreatedObjectTree](util.Must(label.NewCanonicalLabel("@@gazelle++abcdef+go_deps+org_golang_x_lint//a/b:c")))),
		)
	})

	t.Run("SortedAndDeduplicated", func(t *testing.T) {
		require.Equal(
			t,
			[]string{"a+", "b+", "c+", "d+"},
			getRepoNames(t, merge(t, newInlineList("d+"), newInlineList("b+", "d+"), newInlineList("a+", "c+", "d+"))),
		)
	})

	t.Run("Large", func(t *testing.T) {
		var allRepoNames, evenRepoNames, oddRepoNames []string
		for i := range 2000 {
			repoName := fmt.Sprintf("some_module_%04d+", i)
			allRepoNames = append(allRepoNames, repoName)
			if i%2 == 0 {
				evenRepoNames = append(evenRepoNames, repoName)
			} else {
				oddRepoNames = append(oddRepoNames, repoName)
			}
		}

		// Small lists are stored inline, while large ones should
		// be spread out across multiple objects.
		large := merge(t, newInlineList(allRepoNames...))
		require.Greater(t, large.OutgoingReferences.GetDegree(), 0)
		reader.reads = 0
		require.Equal(t, allRepoNames, getRepoNames(t, large))
		objectsCount := reader.reads
		require.Greater(t, objectsCount, 1)

		// Merging identical lists should only read every object
		// once.
		reader.reads = 0
		merged := merge(t, large, large, newInlineList("some_module_0123+"), large)
		require.Equal(t, objectsCount, reader.reads)

		// The way in which repos are spread out across the
		// dependencies should not affect the encoding.
		requireIdentical := func(actual repoNameList) {
			require.Equal(t, large.OutgoingReferences.GetDegree(), actual.OutgoingReferences.GetDegree())
			for i := range large.OutgoingReferences.GetDegree() {
				require.Equal(
					t,
					large.OutgoingReferences.GetOutgoingReference(i).GetLocalReference(),
					actual.OutgoingReferences.GetOutgoingReference(i).GetLocalReference(),
				)
			}
			require.Equal(t, allRepoNames, getRepoNames(t, actual))
		}
		requireIdentical(merged)
		requireIdentical(merge(t, merge(t, newInlineList(oddRepoNames...)), merge(t, newInlineList(evenRepoNames...))))
	})

	t.Run("Toolchains", func(t *testing.T) {
		const toolchain = "@@rules_go+//:toolchain"
		prefetch := func(e transitiveReposEnvironment) *ruleTargetAnalysis[model_core.CreatedObjectTree, model_core.CreatedObjectTree] {
			a := &ruleTargetAnalysis[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
				environment:            e,
				configurationReference: model_core.NewSimpleMessage[model_core.CreatedObjectTree](protoToView[model_analysis_pb.ConfiguredRule_KeyView](&model_analysis_pb.ConfiguredRule_KeyBuilder{}).GetConfigurationReference()),
			}
			a.addToolchainTransitiveRepos(toolchain)
			return a
		}

		a := prefetch(transitiveReposEnvironment{})
		require.True(t, a.missingDependencies)

		a = prefetch(transitiveReposEnvironment{
			incomingEdgeTransitions: map[string]bool{toolchain: true},
		})
		require.True(t, a.missingDependencies)

		a = prefetch(transitiveReposEnvironment{
			incomingEdgeTransitions: map[string]bool{toolchain: true},
			transitiveRepos:         map[string][]string{toolchain: {"go_sdk+", "rules_go+"}},
		})
		require.False(t, a.missingDependencies)
		require.Equal(t, []string{"go_sdk+", "rules_go+"}, getRepoNames(t, merge(t, a.transitiveRepos.lists...)))
	})

	t.Run("LabelAttrs", func(t *testing.T) {
		// The transitive repos of all targets referenced by a
		// label attr should be collected.
		const dependency = "@@dep+//:lib"
		missingDependencies := false
		var l transitiveRepoLists[model_core.CreatedObjectTree]
		createReference := newConfiguredTargetReferenceCreator[model_core.CreatedObjectTree, model_core.CreatedObjectTree](
			transitiveReposEnvironment{
				targetProviders: map[string][]string{dependency: {"dep+", "zlib+"}},
			},
			&labelAttrConfiguration[model_core.CreatedObjectTree]{
				defaultValueLabelsResolved: true,
				originalLabels:             []string{dependency, "@@other+//:lib"},
			},
			&labelAttrConfigurationEntry[model_core.CreatedObjectTree]{
				outputConfigurationReference: model_core.NewSimpleMessage[model_core.CreatedObjectTree](protoToView[model_analysis_pb.ConfiguredRule_KeyView](&model_analysis_pb.ConfiguredRule_KeyBuilder{}).GetConfigurationReference()),
				resolvedLabels:               []string{dependency, "@@other+//:lib"},
			},
			label.CanonicalPackage{},
			&labelAttrRequirements[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
				requiredProviders: protosToViews[model_starlark_pb.ProviderSetView]([]*model_starlark_pb.ProviderSetBuilder{{}}),
			},
			model_core.NewSimpleMessage[model_core.CreatedObjectTree]([]model_starlark_pb.AppliedAspectView(nil)),
			&missingDependencies,
			&l,
			/* onConfiguredTarget = */ nil,
		)

		_, err := createReference(util.Must(label.NewCanonicalLabel(dependency)).AsResolved())
		require.NoError(t, err)
		require.False(t, missingDependencies)
		require.Equal(t, []string{"dep+", "zlib+"}, getRepoNames(t, merge(t, l.lists...)))

		_, err = createReference(util.Must(label.NewCanonicalLabel("@@other+//:lib")).AsResolved())
		require.NoError(t, err)
		require.True(t, missingDependencies)
	})
}
