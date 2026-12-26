package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/assert"
)

func TestCanonicalStarlarkIdentifier(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@rules_go+//go:def.bzl%go_library": "@@rules_go+//go:def.bzl%go_library",
			"@@rules_go+//go/private%_impl":      "@@rules_go+//go/private%_impl",
			"@@rules_foo+//foo.bzl:foo.bzl%ext":  "@@rules_foo+//foo.bzl%ext",
			"@@rules_foo+//:a%b.bzl%c":           "@@rules_foo+//:a%b.bzl%c",
		} {
			identifier, err := label.NewCanonicalStarlarkIdentifier(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, output, identifier.String(), input)
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"@@rules_go+//go:def.bzl":    "canonical Starlark identifier \"@@rules_go+//go:def.bzl\" lacks a '%' between the label and the identifier",
			"@@rules_go+//go:def.bzl%":   "Starlark identifier is empty",
			"@@rules_go+//go:def.bzl%1x": "Starlark identifier \"1x\" must start with a letter or '_', not '1'",
			"@rules_go//go:def.bzl%x":    "canonical label \"@rules_go//go:def.bzl\" must start with \"@@\"",
			"@@rules_go+//go:%x":         "target name is empty",
			"@@rules_go+//go:a:b%x":      "target name \"a:b\" must not contain ':'",
		} {
			_, err := label.NewCanonicalStarlarkIdentifier(input)
			assert.EqualError(t, err, message, input)
		}
	})

	t.Run("ToModuleExtension", func(t *testing.T) {
		for input, output := range map[string]string{
			"@@bazel_features+//private:extensions.bzl%version_extension":                "bazel_features++ui3r3a+version_extension",
			"@@bazel_features+1.2.3//private:extensions.bzl%version_extension":           "bazel_features+1.2.3+ui3r3a+version_extension",
			"@@bazel_features+//private%version_extension":                               "bazel_features++br7s5o+version_extension",
			"@@bazel_features++abcdef+foo+bar//private:extensions.bzl%version_extension": "bazel_features++fco4ai+version_extension",

			// Labels whose target name is redundant should
			// yield the same hash as their full form.
			"@@rules_foo+//foo.bzl:foo.bzl%ext": "rules_foo++vipnop+ext",
			"@@rules_foo+//foo.bzl%ext":         "rules_foo++vipnop+ext",

			// Module extensions with the same name declared in
			// different .bzl files should not collide.
			"@@rules_rust+//rust/private:internal_extensions.bzl%i":  "rules_rust++avr6ho+i",
			"@@rules_rust+//cargo/private:internal_extensions.bzl%i": "rules_rust++jb7eaw+i",
		} {
			moduleExtension := util.Must(label.NewCanonicalStarlarkIdentifier(input)).ToModuleExtension()
			assert.Equal(t, output, moduleExtension.String(), input)
			assert.False(t, moduleExtension.IsRepoRules(), input)
			assert.Equal(t, moduleExtension, util.Must(label.NewModuleExtension(output)), input)
		}
	})
}
