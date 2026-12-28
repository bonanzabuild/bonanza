package build

import (
	"strings"
	"testing"

	"bonanza.build/pkg/bazelclient/formatted"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/model/render"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"
)

func plainText(t *testing.T, n formatted.Node) string {
	var sb strings.Builder
	_, err := formatted.WritePlainText(n, &sb)
	require.NoError(t, err)
	return sb.String()
}

func TestMessageFormatter(t *testing.T) {
	var mf messageFormatter
	doc := render.Sequence(
		render.Concat(render.Styled(render.RoleCallee, "struct"), render.Text("(")),
		render.Text(")"),
		[]render.Doc{
			render.Concat(render.Styled(render.RoleFieldName, "a"), render.Text(" = "), render.Styled(render.RoleLiteral, `"xxxxxxxxxx"`)),
			render.Concat(render.Styled(render.RoleFieldName, "b"), render.Text(" = "), render.Styled(render.RoleReference, `"0123456789abcdef"`)),
		},
		true,
		false,
	)

	t.Run("SingleLine", func(t *testing.T) {
		require.Equal(
			t,
			`struct(a = "xxxxxxxxxx", b = "01234567...")`,
			plainText(t, mf.formatSingleLine(doc)),
		)
	})

	t.Run("MultiLine", func(t *testing.T) {
		// Sequences that don't fit should be spread across
		// multiple lines, using the provided indentation.
		require.Equal(
			t,
			"struct(\n  a = \"xxxxxxxxxx\",\n  b = \"01234567...\",\n)\n",
			plainText(t, FormatDoc(doc, 20, "  ")),
		)
		require.Equal(
			t,
			"struct(a = \"xxxxxxxxxx\", b = \"01234567...\")\n",
			plainText(t, FormatDoc(doc, 80, "  ")),
		)
	})
}

func TestMessageFormatterLinkDescription(t *testing.T) {
	reference, err := model_core.NewDecodable(
		object.MustNewSHA256V1LocalReference("8f6a5e4b3c2d1e0f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f", 100, 0, 0, 0),
		[]byte{1, 2, 3},
	)
	require.NoError(t, err)
	mf := messageFormatter{
		browser:          &browserLinker{baseURL: "http://localhost/", fragment: "#encoders=abc"},
		objectPathPrefix: []string{"object", "-", "SHA256_V1"},
	}
	doc := render.Link(
		render.LinkTarget{Reference: reference, ObjectType: "bonanza.model.command.Action"},
		render.Text("reference"),
	)
	vt100 := func(mf *messageFormatter, doc render.Doc, segments ...evaluation.MessageDescriptionSegment) string {
		description := evaluation.MessageDescription{Segments: segments}
		var sb strings.Builder
		_, err := formatted.WriteVT100(mf.linkDescription(description, formatted.Text(description.String()), doc), &sb)
		require.NoError(t, err)
		return sb.String()
	}
	executingAction := evaluation.MessageDescriptionSegment{Text: "Executing action"}

	t.Run("WithoutFields", func(t *testing.T) {
		output := vt100(&mf, doc, executingAction)
		require.Contains(t, output, "http://localhost/object/-/SHA256_V1/"+model_core.DecodableLocalReferenceToString(reference)+"/bonanza.model.command.Action#encoders=abc")
		require.Contains(t, output, "Executing action")
	})

	t.Run("WithFields", func(t *testing.T) {
		// The description already identifies the message.
		require.Equal(t, "Loading target //:a", vt100(
			&mf,
			doc,
			evaluation.MessageDescriptionSegment{Text: "Loading target "},
			evaluation.MessageDescriptionSegment{Text: "//:a", IsField: true},
		))
	})

	t.Run("WithoutReferences", func(t *testing.T) {
		require.Equal(t, "Executing action", vt100(&mf, render.Text("{}"), executingAction))
	})

	t.Run("WithoutBrowser", func(t *testing.T) {
		require.Equal(t, "Executing action", vt100(&messageFormatter{}, doc, executingAction))
	})
}
