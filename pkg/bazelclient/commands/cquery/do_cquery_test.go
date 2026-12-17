package cquery

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFormatTargetLabel(t *testing.T) {
	require.Equal(t, "//pkg:target", formatTargetLabel("//pkg:target", ""))
	require.Equal(t, "//pkg:target", formatTargetLabel("//pkg:target", "none"))
	require.Equal(t, "//pkg:target (OoPuwf4)", formatTargetLabel("//pkg:target", "OoPuwf4_1VDIBpZFt9EDkbCavuJZFY0RVWFQEAMJWu9KAAAAAAAAAA."))
	require.Equal(t, "//pkg:target (short)", formatTargetLabel("//pkg:target", "short"))
}
