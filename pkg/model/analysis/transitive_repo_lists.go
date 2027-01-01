package analysis

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	"bonanza.build/pkg/storage/object"
)

// transitiveRepoLists keeps track of the transitive repos of the
// dependencies of a target, as stored in
// AnalyzedTarget.transitive_repos, so that the transitive repos of the
// target itself can be computed.
//
// Adding lists does not cause them to be read from storage. This ensures
// that no unnecessary work is performed if the analysis function needs
// to be restarted due to missing dependencies.
type transitiveRepoLists[TReference any] struct {
	lists []model_core.Message[protorecord.RepeatedMessage[model_analysis_pb.RepoNameListView], TReference]
}

// add the transitive repos of a dependency.
func (l *transitiveRepoLists[TReference]) add(list model_core.Message[protorecord.RepeatedMessage[model_analysis_pb.RepoNameListView], TReference]) {
	if !list.Message.IsEmpty() {
		l.lists = append(l.lists, list)
	}
}

// newSingleRepoNameList creates a list of type RepoNameList that only
// contains the repo of a given target.
func newSingleRepoNameList[TReference any](targetLabel label.CanonicalLabel) model_core.Message[protorecord.RepeatedMessage[model_analysis_pb.RepoNameListView], TReference] {
	return model_core.NewSimpleMessage[TReference](
		protorecord.ToView(
			(&list_pb.ListBuilder[model_analysis_pb.RepoNameListView]{}).
				SetElements(protorecord.BuildRepeatedMessage(
					(&model_analysis_pb.RepoNameListBuilder{}).
						SetLeaf(wellknown.NewStringValue(targetLabel.GetCanonicalRepo().String())).
						Build(),
				)).
				Build(),
		).GetElements(),
	)
}

// mergeTransitiveRepoLists computes the union of lists of transitive
// repos. As targets in the same part of the build graph tend to have
// identical transitive repos, objects that are referenced by multiple
// lists are only read once.
//
// The resulting list is always sorted and constructed from scratch, so
// that equal sets of repos are encoded identically.
func (c *baseComputer[TReference, TMetadata]) mergeTransitiveRepoLists(
	ctx context.Context,
	capturer model_core.CreatedObjectCapturer[TMetadata],
	analysisEncoders *Encoders[TReference, TMetadata],
	transitiveRepos *transitiveRepoLists[TReference],
) (model_core.PatchedMessage[protorecord.Built[protorecord.RepeatedMessage[model_analysis_pb.RepoNameListView]], TMetadata], error) {
	type patchedList = model_core.PatchedMessage[protorecord.Built[protorecord.RepeatedMessage[model_analysis_pb.RepoNameListView]], TMetadata]

	repoNames := map[string]struct{}{}
	parentsSeen := map[model_core.Decodable[object.LocalReference]]struct{}{}
	for _, list := range transitiveRepos.lists {
		var errIter error
		for leaf := range btree.AllLeavesSkippingDuplicateParents(
			ctx,
			analysisEncoders.Readers.RepoName,
			list,
			parentsSeen,
			&errIter,
		) {
			repoNames[leaf.Message.GetValue()] = struct{}{}
		}
		if errIter != nil {
			return patchedList{}, fmt.Errorf("failed to iterate transitive repos: %w", errIter)
		}
	}

	treeBuilder := btree.NewBuilder(
		ctx,
		c.btreeOptions(capturer),
		analysisEncoders.Creators.RepoName,
		btree.Summarizer[wellknown.StringValueView, wellknown.EmptyView, struct{}](btree.NoSummarizer[wellknown.StringValueView]{}),
	)
	defer treeBuilder.Discard()
	for _, repoName := range slices.Sorted(maps.Keys(repoNames)) {
		if err := treeBuilder.PushLeaf(
			model_core.NewSimplePatchedMessage[TMetadata](wellknown.NewStringValue(repoName)),
			struct{}{},
		); err != nil {
			return patchedList{}, err
		}
	}
	nodes, err := treeBuilder.FinalizeList()
	if err != nil {
		return patchedList{}, err
	}
	return model_core.NewPatchedMessage(btree.BuildAll(nodes.Message), nodes.Patcher), nil
}
