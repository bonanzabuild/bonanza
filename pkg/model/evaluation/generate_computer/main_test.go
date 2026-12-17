package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateComputerDefinition(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		require.NoError(t, validateComputerDefinition(&computerDefinition{
			Functions: map[string]functionDefinition{
				"Package": {FrontierTier: "loading"},
				"Target":  {DependsOn: []string{"Package"}},
			},
			FrontierTiers: []frontierTierDefinition{{Name: "loading"}},
		}))
	})

	t.Run("UnknownDependency", func(t *testing.T) {
		require.EqualError(t, validateComputerDefinition(&computerDefinition{
			Functions: map[string]functionDefinition{
				"Target": {DependsOn: []string{"Package"}},
			},
		}), "function Target depends on unknown function Package")
	})

	t.Run("UnknownFrontierTier", func(t *testing.T) {
		require.EqualError(t, validateComputerDefinition(&computerDefinition{
			Functions: map[string]functionDefinition{
				"Package": {FrontierTier: "loading"},
			},
		}), "function Package belongs to unknown frontier tier \"loading\"")
	})
}
