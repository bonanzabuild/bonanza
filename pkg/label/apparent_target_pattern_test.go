package label_test

import (
	"testing"

	"bonanza.build/pkg/label"

	"github.com/stretchr/testify/assert"
)

func TestApparentTargetPattern(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for input, output := range map[string]string{
			"@foo":                  "@foo",
			"@foo//:foo":            "@foo",
			"@foo//...":             "@foo//...",
			"@foo//bar/...:all":     "@foo//bar/...",
			"@@a+//...:all-targets": "@@a+//...:*",
			"@@//...":               "@@//...",
			"@@//:all":              "@@//:all",
		} {
			targetPattern, err := label.NewApparentTargetPattern(input)
			if assert.NoError(t, err, input) {
				assert.Equal(t, output, targetPattern.String(), input)
			}
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for input, message := range map[string]string{
			"//...":         "apparent target pattern \"//...\" must start with \"@\"",
			"@@":            "apparent target pattern \"@@\" lacks a canonical repo name or \"//\" after \"@@\"",
			"@foo:all":      "repo \"@foo\" must be followed by \"//\", not \":all\"",
			"@foo//...:foo": "\"...\" may only be followed by \":all\", \":all-targets\" or \":*\", not \":foo\"",
		} {
			_, err := label.NewApparentTargetPattern(input)
			assert.EqualError(t, err, message, input)
		}
	})
}
