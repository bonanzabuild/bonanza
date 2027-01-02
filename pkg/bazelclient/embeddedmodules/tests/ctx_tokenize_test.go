package tests_test

import (
	"testing"

	"bonanza.build/pkg/starlark/eval"

	"github.com/stretchr/testify/require"
)

func TestCtxTokenize(t *testing.T) {
	thread, globals, _ := execBuiltinsCoreFile(t, "wrappers.bzl", "ctx_tokenize = _ctx_tokenize\n")
	tokenize := func(option string) (eval.Value, error) {
		return eval.Call(thread, globals["ctx_tokenize"], eval.Args{Positional: []eval.Value{eval.String(option)}})
	}

	// Test cases are the ones of Bazel's ShellUtilsTest, followed by
	// ones covering behaviour that differs from a Bourne shell.
	for input, expected := range map[string][]string{
		"":                                 {},
		"-DASMV":                           {"-DASMV"},
		"-DNO_UNDERLINE":                   {"-DNO_UNDERLINE"},
		"-DASMV -DNO_UNDERLINE":            {"-DASMV", "-DNO_UNDERLINE"},
		"-Wno-foo -Wno-b -Wno-c":           {"-Wno-foo", "-Wno-b", "-Wno-c"},
		`-DDES_LONG="unsigned int" -wd310`: {"-DDES_LONG=unsigned int", "-wd310"},

		// Nested quotation.
		`-Dfoo='foo"bar' -Dwiz`: {`-Dfoo=foo"bar`, "-Dwiz"},
		`-Dfoo="foo'bar" -Dwiz`: {`-Dfoo=foo'bar`, "-Dwiz"},

		// Backslash escapes, which are not quoted, between
		// single quotes, and between double quotes.
		`-Dfoo=\'foo -Dbar`:   {`-Dfoo='foo`, "-Dbar"},
		`-Dfoo=\"foo -Dbar`:   {`-Dfoo="foo`, "-Dbar"},
		`-Dfoo=\\foo -Dbar`:   {`-Dfoo=\foo`, "-Dbar"},
		`-Dfoo='\'foo -Dbar`:  {`-Dfoo=\foo`, "-Dbar"},
		`-Dfoo='\"foo' -Dbar`: {`-Dfoo=\"foo`, "-Dbar"},
		`-Dfoo='\\foo' -Dbar`: {`-Dfoo=\\foo`, "-Dbar"},
		`-Dfoo="\'foo" -Dbar`: {`-Dfoo=\'foo`, "-Dbar"},
		`-Dfoo="\"foo" -Dbar`: {`-Dfoo="foo`, "-Dbar"},
		`-Dfoo="\\foo" -Dbar`: {`-Dfoo=\foo`, "-Dbar"},

		// Separators, and tokens that are empty.
		"  a\t b ":    {"a", "b"},
		`a\ b`:        {"a b"},
		`'' a "" b''`: {"", "a", "", "b"},
		"a\nb":        {"a\nb"},
		`"\$a"`:       {`\$a`},
		"é 'ü x'":     {"é", "ü x"},
	} {
		t.Run(input, func(t *testing.T) {
			result, err := tokenize(input)
			require.NoError(t, err)
			actual := []string{}
			for _, token := range toSlice(t, thread, result) {
				actual = append(actual, string(token.(eval.String)))
			}
			require.Equal(t, expected, actual)
		})
	}

	for input, expected := range map[string]string{
		`-Dfoo="bar`:  "unterminated quotation",
		`-Dfoo='bar`:  "unterminated quotation",
		`-Dfoo="b'ar`: "unterminated quotation",
		`foo\`:        "backslash at end of string",
		`"foo\`:       "backslash at end of string",
	} {
		t.Run(input, func(t *testing.T) {
			_, err := tokenize(input)
			require.ErrorContains(t, err, expected+" while tokenizing '"+input+"'")
		})
	}
}
