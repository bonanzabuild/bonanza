package analysis_test

import (
	"testing"

	"bonanza.build/pkg/model/analysis"
	"bonanza.build/pkg/model/evaluation"

	"github.com/stretchr/testify/require"
)

func TestNeverCachedKeyTypes(t *testing.T) {
	// The functions declared never cached in computer.json must be
	// accepted by builders.
	frontier, err := evaluation.NewFrontier(analysis.FrontierTiers)
	require.NoError(t, err)
	neverCached, err := evaluation.NewNeverCachedKeyTypes(analysis.NeverCachedKeyTypes, frontier)
	require.NoError(t, err)
	require.NotNil(t, neverCached)
	require.Contains(t, analysis.NeverCachedKeyTypes, "bonanza.model.analysis.Target.Key")
	require.Contains(t, analysis.NeverCachedKeyTypes, "bonanza.model.analysis.SourceTree.Key")
}
