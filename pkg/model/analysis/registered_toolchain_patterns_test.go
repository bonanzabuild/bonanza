package analysis_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestRegisteredToolchainPatterns(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	newEnvironment := func(ignoreRootModuleDevDependencies bool) *MockRegisteredToolchainPatternsEnvironmentForTesting {
		e := NewMockRegisteredToolchainPatternsEnvironmentForTesting(ctrl)
		e.EXPECT().GetFileAccessParametersObject(gomock.Any()).Return(bct.newFileReader(), true).AnyTimes()
		e.EXPECT().GetModulesWithMultipleVersionsObject(gomock.Any()).Return(map[label.Module]model_analysis.OverrideVersions{}, true)
		e.EXPECT().GetRootModuleValue(gomock.Any()).
			Return(testMessageBuilderView[model_analysis_pb.RootModule_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
				(&model_analysis_pb.RootModule_ValueBuilder{}).
					SetRootModuleName("my_module").
					SetIgnoreRootModuleDevDependencies(ignoreRootModuleDevDependencies),
			))).
			AnyTimes()
		for moduleInstance, contents := range map[string]string{
			"my_module+": `
module(name = "my_module")
bazel_dep(name = "rules_foo", version = "1.0")
register_toolchains("@foo_toolchains//:all", "//toolchains:b")
register_toolchains("//toolchains:dev", dev_dependency = True)
register_toolchains("//toolchains:a")
`,
			"rules_foo+": `
module(name = "rules_foo")
register_execution_platforms("//:platform")
register_toolchains("//...")
register_toolchains("//:dev", dev_dependency = True)
`,
			"bazel_tools+": `
module(name = "bazel_tools")
`,
		} {
			e.EXPECT().GetModuleDotBazelContentsValue(
				eqKey((&model_analysis_pb.ModuleDotBazelContents_KeyBuilder{}).SetModuleInstance(moduleInstance)),
			).Return(newTestModuleDotBazelContentsValue(contents))
		}
		return e
	}
	expectCanonicalRepoName := func(e *MockRegisteredToolchainPatternsEnvironmentForTesting, value model_core.Message[model_analysis_pb.CanonicalRepoName_ValueView, model_core.CreatedObjectTree]) {
		e.EXPECT().GetCanonicalRepoNameValue(
			eqKey((&model_analysis_pb.CanonicalRepoName_KeyBuilder{}).
				SetFromCanonicalRepo("my_module+").
				SetToApparentRepo("foo_toolchains")),
		).Return(value)
	}
	fooToolchains := testMessageBuilderView[model_analysis_pb.CanonicalRepoName_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
		(&model_analysis_pb.CanonicalRepoName_ValueBuilder{}).SetToCanonicalRepo("rules_foo++abcdef+ext+foo_toolchains"),
	))
	compute := func(e *MockRegisteredToolchainPatternsEnvironmentForTesting) (model_core.PatchedMessage[*model_analysis_pb.RegisteredToolchainPatterns_ValueBuilder, model_core.CreatedObjectTree], error) {
		return bct.computer.ComputeRegisteredToolchainPatternsValue(
			ctx,
			testBuilderView[model_analysis_pb.RegisteredToolchainPatterns_KeyView](&model_analysis_pb.RegisteredToolchainPatterns_KeyBuilder{}),
			e,
		)
	}

	t.Run("MissingCanonicalRepoName", func(t *testing.T) {
		// If the repo of one of the patterns can't be resolved
		// yet, processing of the other modules should continue,
		// so that their dependencies are requested as well.
		e := newEnvironment(false)
		expectCanonicalRepoName(e, model_core.Message[model_analysis_pb.CanonicalRepoName_ValueView, model_core.CreatedObjectTree]{})

		_, err := compute(e)
		require.ErrorIs(t, err, evaluation.ErrMissingDependency)
	})

	t.Run("Success", func(t *testing.T) {
		// Patterns should be returned in the order in which they
		// are registered, starting with those of the root
		// module. Development dependencies of modules other
		// than the root module should be ignored.
		e := newEnvironment(false)
		expectCanonicalRepoName(e, fooToolchains)

		value, err := compute(e)
		require.NoError(t, err)
		requireEqualBuilders(t, (&model_analysis_pb.RegisteredToolchainPatterns_ValueBuilder{}).
			SetTargetPatterns(protorecord.BuildRepeatedString(
				"@@rules_foo++abcdef+ext+foo_toolchains//:all",
				"@@my_module+//toolchains:b",
				"@@my_module+//toolchains:dev",
				"@@my_module+//toolchains:a",
				"@@rules_foo+//...",
			)), value.Message)
	})

	t.Run("IgnoreRootModuleDevDependencies", func(t *testing.T) {
		// Development dependencies of the root module should be
		// ignored as well if --ignore_dev_dependency is set.
		e := newEnvironment(true)
		expectCanonicalRepoName(e, fooToolchains)

		value, err := compute(e)
		require.NoError(t, err)
		requireEqualBuilders(t, (&model_analysis_pb.RegisteredToolchainPatterns_ValueBuilder{}).
			SetTargetPatterns(protorecord.BuildRepeatedString(
				"@@rules_foo++abcdef+ext+foo_toolchains//:all",
				"@@my_module+//toolchains:b",
				"@@my_module+//toolchains:a",
				"@@rules_foo+//...",
			)), value.Message)
	})
}
