package command_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/model/chunking"
	model_command "bonanza.build/pkg/model/command"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	model_encoding "bonanza.build/pkg/model/encoding"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_command_pb "bonanza.build/pkg/proto/model/command"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

var (
	testPathPatternOptions = btree.Options[model_core.ReferenceMetadata]{
		ChunkingParameters: util.Must(chunking.NewParameters(1024, 8*1024, object.SHA256V1ReferenceFormat)),
	}
	testPathPatternCreator = model_core.NewDeterministicMessageObjectCreator[model_core.ReferenceMetadata, model_command_pb.PathPatternView](
		object.SHA256V1ReferenceFormat,
		model_encoding.NewChainedDeterministicBinaryEncoder(nil),
	)
	testPathPatternChildListCreator = model_core.NewDeterministicMessageObjectCreator[model_core.ReferenceMetadata, list_pb.ListView[model_command_pb.PathPattern_ChildNodeView]](
		object.SHA256V1ReferenceFormat,
		model_encoding.NewChainedDeterministicBinaryEncoder(nil),
	)
)

func newTestComponentPath(names ...string) path.ComponentPath {
	var p path.ComponentPath
	for _, name := range names {
		p = append(p, path.MustNewComponent(name))
	}
	return p
}

// getPathPatternLeaves returns the paths of all parts of a pattern that
// match everything, in the order in which they are stored. The pattern
// needs to be small enough that no children are stored in separate
// objects.
func getPathPatternLeaves(t *testing.T, pattern model_core.PatchedMessage[protorecord.Built[model_command_pb.PathPatternView], model_core.ReferenceMetadata]) []string {
	var leaves []string
	var visit func(p *path.Trace, pattern model_core.Message[model_command_pb.PathPatternView, object.LocalReference])
	visit = func(p *path.Trace, pattern model_core.Message[model_command_pb.PathPatternView, object.LocalReference]) {
		children, err := model_command.PathPatternGetChildren(t.Context(), nil, nil, pattern)
		require.NoError(t, err)
		if len(children) == 0 {
			leaves = append(leaves, p.GetUNIXString())
		}
		for _, child := range children {
			visit(
				p.Append(path.MustNewComponent(child.Message.GetName())),
				model_core.Nested(child, child.Message.GetPattern()),
			)
		}
	}
	visit(nil, model_core.NewSimpleMessage[object.LocalReference](protorecord.ToView(pattern.Message)))
	return leaves
}

func TestPrependDirectoryToPathPattern(t *testing.T) {
	for expected, directoryPath := range map[string]path.ComponentPath{
		// Prepending an empty path should have no effect.
		"d":       nil,
		"a/d":     newTestComponentPath("a"),
		"a/b/c/d": newTestComponentPath("a", "b", "c"),
	} {
		var set model_command.PathPatternSet[model_core.ReferenceMetadata]
		set.Add(newTestComponentPath("d"))
		pattern, err := set.Build(t.Context(), testPathPatternOptions, testPathPatternCreator, testPathPatternChildListCreator)
		require.NoError(t, err)

		pattern, err = model_command.PrependDirectoryToPathPattern(t.Context(), testPathPatternOptions, testPathPatternCreator, testPathPatternChildListCreator, directoryPath, pattern)
		require.NoError(t, err)
		require.Equal(t, []string{expected}, getPathPatternLeaves(t, pattern))
	}
}

func TestPathPatternSet(t *testing.T) {
	for name, testCase := range map[string]struct {
		paths    []path.ComponentPath
		expected []string
	}{
		"RootDirectory": {
			paths:    []path.ComponentPath{nil},
			expected: []string{"."},
		},
		"Sorted": {
			// Children need to be sorted by name, and
			// share common parent directories.
			paths: []path.ComponentPath{
				newTestComponentPath("b"),
				newTestComponentPath("a", "d"),
				newTestComponentPath("a.txt"),
				newTestComponentPath("a", "c"),
			},
			expected: []string{"a/c", "a/d", "a.txt", "b"},
		},
		"Overlapping": {
			// Paths below ones that are already matched in
			// full are redundant.
			paths: []path.ComponentPath{
				newTestComponentPath("a", "b", "c"),
				newTestComponentPath("a", "b"),
				newTestComponentPath("a", "b", "d"),
			},
			expected: []string{"a/b"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var set model_command.PathPatternSet[model_core.ReferenceMetadata]
			for _, p := range testCase.paths {
				set.Add(p)
			}
			pattern, err := set.Build(t.Context(), testPathPatternOptions, testPathPatternCreator, testPathPatternChildListCreator)
			require.NoError(t, err)
			require.Equal(t, testCase.expected, getPathPatternLeaves(t, pattern))
		})
	}
}
