package render_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/render"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"
)

func diffDocs(a, b render.Doc) render.Diff {
	options := render.LayoutOptions{BreakGroups: true}
	return render.NewDiff(render.Layout(a, options), render.Layout(b, options))
}

// formatDiffLines converts lines to text, placing text that was removed
// and added on lines that were modified between brackets.
func formatDiffLines(lines []render.DiffLine) string {
	var sb strings.Builder
	for _, line := range lines {
		sb.WriteString(map[render.DiffOperation]string{
			render.DiffEqual:    " ",
			render.DiffRemoved:  "-",
			render.DiffAdded:    "+",
			render.DiffModified: "~",
		}[line.Operation])
		sb.WriteString(strings.Repeat("  ", line.Indent))
		for i, cell := range line.Cells {
			if i > 0 {
				sb.WriteByte('|')
			}
			for _, segment := range cell {
				switch {
				case line.Operation != render.DiffModified || segment.Operation == render.DiffEqual:
					sb.WriteString(segment.Text)
				case segment.Operation == render.DiffRemoved:
					sb.WriteString("[-" + segment.Text + "-]")
				case segment.Operation == render.DiffModified:
					sb.WriteString("<" + segment.Previous.Text + "=>" + segment.Text + ">")
				default:
					sb.WriteString("{+" + segment.Text + "+}")
				}
			}
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func TestLayoutBreakGroups(t *testing.T) {
	doc := call("f", list("1"), list())
	require.Equal(
		t,
		"f(\n    [\n        1,\n    ],\n    [],\n)",
		layout(doc, render.LayoutOptions{BreakGroups: true, Width: 80}),
	)
	require.Equal(t, "f([1], [])", layout(doc, render.LayoutOptions{BreakGroups: true, SingleLine: true}))
}

func TestNewDiff(t *testing.T) {
	t.Run("Equal", func(t *testing.T) {
		diff := diffDocs(list("1", "2"), list("1", "2"))
		require.False(t, diff.HasChanges())
		require.False(t, diff.OnlyReferencesDiffer)
		require.Equal(t, " [\n   1,\n   2,\n ]\n", formatDiffLines(diff.Lines))
	})

	t.Run("Empty", func(t *testing.T) {
		diff := diffDocs(render.Text(""), render.Text("a"))
		require.Equal(t, "~{+a+}\n", formatDiffLines(diff.Lines))
	})

	t.Run("Replaced", func(t *testing.T) {
		// The line should only be displayed once, highlighting
		// the words that differ.
		diff := diffDocs(list("1", `"libfoo.a"`, "3"), list("1", `"libbar.a"`, "3"))
		require.True(t, diff.HasChanges())
		require.False(t, diff.OnlyReferencesDiffer)
		require.Equal(t, 0, diff.RemovedCount)
		require.Equal(t, 0, diff.AddedCount)
		require.Equal(t, 1, diff.ModifiedCount)
		require.Equal(
			t,
			" [\n   1,\n~  \"[-libfoo-]{+libbar+}.a\",\n   3,\n ]\n",
			formatDiffLines(diff.Lines),
		)

		// Values that have nothing in common should still be
		// merged if it's unambiguous that one replaces the other.
		diff = diffDocs(list("1", "true"), list("1", "false"))
		require.Equal(t, " [\n   1,\n~  [-true-]{+false+},\n ]\n", formatDiffLines(diff.Lines))
	})

	t.Run("Unrelated", func(t *testing.T) {
		// Lines that don't resemble each other should be kept
		// separate. Ones that do should be merged, even if they
		// are not at the same offset.
		diff := diffDocs(
			list(`"apple"`, `"//pkg:foo.txt"`),
			list(`"zebra"`, `"queen"`, `"//pkg:bar.txt"`),
		)
		require.Equal(
			t,
			" [\n-  \"apple\",\n+  \"zebra\",\n+  \"queen\",\n~  \"//pkg:[-foo-]{+bar+}.txt\",\n ]\n",
			formatDiffLines(diff.Lines),
		)
	})

	t.Run("Inserted", func(t *testing.T) {
		diff := diffDocs(list("1", "3"), list("1", "2", "3"))
		require.Equal(t, 0, diff.RemovedCount)
		require.Equal(t, 1, diff.AddedCount)
		require.Equal(t, " [\n   1,\n+  2,\n   3,\n ]\n", formatDiffLines(diff.Lines))
	})

	t.Run("TableRows", func(t *testing.T) {
		newTable := func(size string) render.Doc {
			return render.Table(
				[]render.TableColumn{{Name: "Size"}, {Name: "Path"}},
				[][]render.Doc{
					{render.Text("1"), render.Text("a")},
					{render.Text(size), render.Text("b")},
				},
			)
		}
		diff := diffDocs(newTable("2"), newTable("3"))
		require.Equal(t, " 1 |a\n~[-2-]{+3+}|b\n", formatDiffLines(diff.Lines))
	})

	t.Run("TableAlignment", func(t *testing.T) {
		// Columns should remain aligned, even if cells contain
		// values of both documents.
		newTable := func(rows ...[3]string) render.Doc {
			docs := make([][]render.Doc, 0, len(rows))
			for _, row := range rows {
				docs = append(docs, []render.Doc{render.Text(row[0]), render.Text(row[1]), render.Text(row[2])})
			}
			return render.Table(
				[]render.TableColumn{{Name: "Type"}, {Name: "Size", AlignRight: true}, {Name: "Path"}},
				docs,
			)
		}
		diff := diffDocs(
			newTable([3]string{"file", "9", "a"}, [3]string{"dir", "", "longer"}),
			newTable([3]string{"file", "16", "a"}, [3]string{"dir", "", "longer"}, [3]string{"file", "7", "z"}),
		)
		require.Equal(
			t,
			"~file|[-9-]{+16+}|a\n dir |   |longer\n+file|  7|z\n",
			formatDiffLines(diff.Lines),
		)
	})

	t.Run("RowPositions", func(t *testing.T) {
		// Line numbers should not cause lines to differ, or to be
		// considered similar. They should be aligned, even if they
		// have a different number of digits.
		newFile := func(lines ...string) render.Doc {
			rows := make([][]render.Doc, 0, len(lines))
			for i, line := range lines {
				rows = append(rows, []render.Doc{render.Text(fmt.Sprint(i + 8)), render.Text(line)})
			}
			return render.Table(
				[]render.TableColumn{
					{Name: "Line", AlignRight: true, RowPosition: true},
					{Name: "Text"},
				},
				rows,
			)
		}
		diff := diffDocs(
			newFile("one", "two", "three four"),
			newFile("zero", "one", "three five"),
		)
		require.Equal(
			t,
			"+ 8|zero\n  9|one\n- 9|two\n~10|three [-four-]{+five+}\n",
			formatDiffLines(diff.Lines),
		)

		diff = diffDocs(newFile("one", "two"), newFile("zero", "one", "two"))
		require.Equal(t, "+ 8|zero\n  9|one\n 10|two\n", formatDiffLines(diff.Lines))
	})

	t.Run("References", func(t *testing.T) {
		newTarget := func(hash, objectType string) render.LinkTarget {
			return render.LinkTarget{
				Reference:  model_core.Decodable[object.LocalReference]{Value: object.MustNewSHA256V1LocalReference(strings.Repeat(hash, 32), 100, 0, 0, 0)},
				ObjectType: objectType,
			}
		}

		// Links to different objects having the same text.
		target1, target2 := newTarget("11", "Foo"), newTarget("22", "Foo")
		newDoc := func(target render.LinkTarget, name string) render.Doc {
			return call(name, render.Link(target, render.Text("<contents>")))
		}
		diff := diffDocs(newDoc(target1, "f"), newDoc(target2, "f"))
		require.True(t, diff.OnlyReferencesDiffer)
		require.Equal(t, " f(\n~  <<contents>=><contents>>,\n )\n", formatDiffLines(diff.Lines))
		previous, current, ok := diff.Lines[1].Cells[0][0].GetLinks()
		require.True(t, ok)
		require.Equal(t, target1, previous)
		require.Equal(t, target2, current)

		// References that are displayed as text.
		diff = diffDocs(
			render.Reference(target1.Reference, "Foo"),
			render.Reference(target2.Reference, "Foo"),
		)
		require.True(t, diff.OnlyReferencesDiffer)

		// Other differences being present.
		diff = diffDocs(newDoc(target1, "f"), newDoc(target2, "g"))
		require.True(t, diff.HasChanges())
		require.False(t, diff.OnlyReferencesDiffer)

		// Objects of different types can't be compared.
		diff = diffDocs(newDoc(target1, "f"), newDoc(newTarget("22", "Bar"), "f"))
		require.False(t, diff.OnlyReferencesDiffer)
		_, _, ok = diff.Lines[1].Cells[0][0].GetLinks()
		require.False(t, ok)

		// References embedded in text, such as paths of output
		// files. These should never be split.
		reference1 := model_core.DecodableLocalReferenceToString(target1.Reference)
		reference2 := model_core.DecodableLocalReferenceToString(target2.Reference)
		diff = diffDocs(
			render.Text("bazel-out/"+reference1+"/bin/a"),
			render.Text("bazel-out/"+reference2+"/bin/a"),
		)
		require.True(t, diff.OnlyReferencesDiffer)
		require.Equal(
			t,
			"~bazel-out/<"+reference1+"=>"+reference2+">/bin/a\n",
			formatDiffLines(diff.Lines),
		)
		diff = diffDocs(
			render.Text("bazel-out/"+reference1+"/bin/a"),
			render.Text("bazel-out/"+reference2+"/bin/b"),
		)
		require.False(t, diff.OnlyReferencesDiffer)
		require.Equal(
			t,
			"~bazel-out/[-"+reference1+"/bin/a-]{+"+reference2+"/bin/b+}\n",
			formatDiffLines(diff.Lines),
		)
	})

	t.Run("Random", func(t *testing.T) {
		// Removing the lines that were added should yield the
		// first document, and vice versa. The number of lines
		// that are retained should be maximal.
		r := rand.New(rand.NewSource(1))
		for range 500 {
			newLines := func() []string {
				lines := make([]string, r.Intn(12))
				for i := range lines {
					lines[i] = []string{"foo.a", "foo.b", "bar.a", "baz"}[r.Intn(4)]
				}
				return lines
			}
			newBlocks := func(lines []string) []render.Block {
				blocks := make([]render.Block, 0, len(lines))
				for _, line := range lines {
					blocks = append(blocks, render.Block{Segments: []render.Segment{{Text: line}}})
				}
				return blocks
			}
			a, b := newLines(), newLines()
			diff := render.NewDiff(newBlocks(a), newBlocks(b))

			gotA, gotB := []string{}, []string{}
			equal := 0
			for _, line := range diff.Lines {
				textA, textB := "", ""
				for _, segment := range line.Cells[0] {
					if segment.Operation != render.DiffAdded {
						textA += segment.Text
					}
					if segment.Operation != render.DiffRemoved {
						textB += segment.Text
					}
				}
				if line.Operation != render.DiffAdded {
					gotA = append(gotA, textA)
				}
				if line.Operation != render.DiffRemoved {
					gotB = append(gotB, textB)
				}
				if line.Operation == render.DiffEqual {
					equal++
				}
			}
			require.Equal(t, a, gotA)
			require.Equal(t, b, gotB)

			lengths := make([][]int, len(a)+1)
			lengths[0] = make([]int, len(b)+1)
			for i := range a {
				lengths[i+1] = make([]int, len(b)+1)
				for j := range b {
					if a[i] == b[j] {
						lengths[i+1][j+1] = lengths[i][j] + 1
					} else {
						lengths[i+1][j+1] = max(lengths[i][j+1], lengths[i+1][j])
					}
				}
			}
			require.Equal(t, lengths[len(a)][len(b)], equal)
		}
	})

	t.Run("TooDifferent", func(t *testing.T) {
		// Computing a minimal diff would be too expensive. The
		// common start and end should still be detected.
		newList := func(prefix string) render.Doc {
			elements := make([]string, 0, 3000)
			for i := range 3000 {
				elements = append(elements, fmt.Sprint(prefix, i))
			}
			return list(elements...)
		}
		diff := diffDocs(newList("removed"), newList("x"))
		require.Equal(t, 3000, diff.RemovedCount+diff.ModifiedCount)
		require.Equal(t, 3000, diff.AddedCount+diff.ModifiedCount)
		require.Equal(t, render.DiffEqual, diff.Lines[0].Operation)
		require.Equal(t, render.DiffEqual, diff.Lines[len(diff.Lines)-1].Operation)
	})
}

func TestDiffGetHunks(t *testing.T) {
	newDoc := func(value string) render.Doc {
		return call(
			"f",
			call("g", list("1", "2", "3", "4", value, "6", "7")),
			call("h"),
		)
	}
	diff := diffDocs(newDoc("5"), newDoc("x"))
	hunks := diff.GetHunks(1)
	require.Len(t, hunks, 3)

	// Lines enclosing the change should be displayed.
	require.Equal(t, 0, hunks[0].SkippedCount)
	require.Equal(t, " f(\n   g(\n     [\n", formatDiffLines(hunks[0].Lines))
	require.Equal(t, 3, hunks[1].SkippedCount)
	require.Equal(t, "       4,\n~      [-5-]{+x+},\n       6,\n", formatDiffLines(hunks[1].Lines))
	require.Equal(t, 5, hunks[2].SkippedCount)
	require.Empty(t, hunks[2].Lines)

	unchanged := diffDocs(newDoc("5"), newDoc("5"))
	hunks = unchanged.GetHunks(1)
	require.Len(t, hunks, 1)
	require.Empty(t, hunks[0].Lines)
}
