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

	t.Run("ImpureNeverCached", func(t *testing.T) {
		// Functions that execute commands, fetch files or read
		// anything else than the values of their dependencies
		// may yield different values when recomputed.
		require.EqualError(t, validateComputerDefinition(&computerDefinition{
			Functions: map[string]functionDefinition{
				"RawActionResult": {Impure: "executes commands", NeverCached: true},
			},
		}), "function RawActionResult cannot be never cached, as it is not pure: executes commands")
	})

	t.Run("NeverCachedHoistingImpure", func(t *testing.T) {
		// Parents of keys that are never cached would look up
		// RawActionResult whenever they are looked up, even if
		// it is only reached through another function that is
		// never cached.
		require.EqualError(t, validateComputerDefinition(&computerDefinition{
			Functions: map[string]functionDefinition{
				"ActionResult":    {DependsOn: []string{"RawActionResult"}, NeverCached: true},
				"RawActionResult": {Impure: "executes commands"},
			},
		}), "function ActionResult cannot be never cached, as its parents would then look up the results of impure function RawActionResult, which is not part of the frontier, whenever they are looked up themselves")
		require.Equal(t, "RawActionResult", getHoistedImpureFunction(&computerDefinition{
			Functions: map[string]functionDefinition{
				"ActionResult":           {DependsOn: []string{"RawActionResult"}, NeverCached: true},
				"RawActionResult":        {Impure: "executes commands"},
				"SuccessfulActionResult": {DependsOn: []string{"ActionResult"}, NeverCached: true},
			},
		}, "SuccessfulActionResult"))

		// Parents of SuccessfulActionResult look up ActionResult,
		// which is cached.
		require.NoError(t, validateComputerDefinition(&computerDefinition{
			Functions: map[string]functionDefinition{
				"ActionResult":           {DependsOn: []string{"RawActionResult"}},
				"RawActionResult":        {Impure: "executes commands"},
				"SuccessfulActionResult": {DependsOn: []string{"ActionResult"}, NeverCached: true},
			},
		}))

		// Impure functions that are part of the frontier are
		// never nested, regardless of whether keys above them
		// are cached.
		require.NoError(t, validateComputerDefinition(&computerDefinition{
			Functions: map[string]functionDefinition{
				"ModuleExtensionRepo":  {DependsOn: []string{"ModuleExtensionRepos"}, NeverCached: true},
				"ModuleExtensionRepos": {FrontierTier: "repo", Impure: "runs module extensions"},
			},
			FrontierTiers: []frontierTierDefinition{{Name: "repo"}},
		}))
	})
}
