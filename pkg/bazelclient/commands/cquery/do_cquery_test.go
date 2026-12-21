package cquery

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFormatConfiguredTargetLabel(t *testing.T) {
	require.Equal(t, "//pkg:target (null)", formatConfiguredTargetLabel("//pkg:target", ""))
	require.Equal(t, "//pkg:target (null)", formatConfiguredTargetLabel("//pkg:target", "none"))
	require.Equal(
		t,
		"//pkg:target (OoPuwf4_1VDIBpZFt9EDkbCavuJZFY0RVWFQEAMJWu9KAAAAAAAAAA.)",
		formatConfiguredTargetLabel("//pkg:target", "OoPuwf4_1VDIBpZFt9EDkbCavuJZFY0RVWFQEAMJWu9KAAAAAAAAAA."),
	)
}
