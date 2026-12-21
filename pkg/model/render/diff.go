package render

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DiffOperation describes whether a line, or a piece of text on a line,
// is present in the first document, the second document, or both.
type DiffOperation int

const (
	// DiffEqual is used for lines and text that are part of both
	// documents.
	DiffEqual DiffOperation = iota
	// DiffRemoved is used for lines and text that are only part of
	// the first document.
	DiffRemoved
	// DiffAdded is used for lines and text that are only part of the
	// second document.
	DiffAdded
	// DiffModified is used for lines that are part of both documents,
	// but contain text that differs. It is also used for references
	// that were replaced by other ones.
	DiffModified
)

// DiffSegment is a piece of text on a line that is part of a diff.
type DiffSegment struct {
	Segment
	Operation DiffOperation
	// If the operation is DiffModified, the reference in the first
	// document that was replaced by this one.
	//
	// If the text of both is identical, it is merely a description of
	// the object (e.g., the name of a file). If the text of both is
	// empty, the descriptions differ. These are then part of the
	// segments preceding it.
	Previous *Segment
}

// GetLinks returns the objects to which a reference that was replaced
// links in the first and second document. It returns false if the objects
// can't be compared, due to them being of different or unknown types.
func (ds *DiffSegment) GetLinks() (LinkTarget, LinkTarget, bool) {
	if ds.Previous == nil || ds.Previous.Link == nil || ds.Link == nil || ds.Previous.Link.ObjectType != ds.Link.ObjectType {
		return LinkTarget{}, LinkTarget{}, false
	}
	return *ds.Previous.Link, *ds.Link, true
}

// DiffLine is a line of text or row of a table that is part of a diff.
type DiffLine struct {
	Operation DiffOperation
	Indent    int
	// The cells of the row. Lines of text consist of a single cell.
	//
	// Cells of tables are padded, so that columns are aligned if all
	// cells are separated by the same amount of space.
	//
	// Cells in columns having TableColumn.RowPosition set are never
	// marked as being removed or added. If a row is part of both
	// documents, they contain the position in the second document.
	Cells [][]DiffSegment

	// Whether the line is a row of a table, and the columns of the
	// table if none of the cells of the row span multiple columns.
	isTableRow bool
	columns    []TableColumn
}

// Diff contains the differences between two documents that have been
// laid out.
type Diff struct {
	Lines []DiffLine
	// The number of lines that are only part of the first document,
	// only part of the second document, and part of both documents in
	// a modified form.
	RemovedCount  int
	AddedCount    int
	ModifiedCount int
	// Set if the documents differ, but only in the objects to which
	// they refer.
	OnlyReferencesDiffer bool
}

// diffInputLine is a line of text or row of a table that is provided as
// input to the diffing algorithm.
type diffInputLine struct {
	indent int
	cells  [][]Segment
	// Whether the line is a row of a table, and the columns of the
	// table if none of the cells of the row span multiple columns.
	isTableRow bool
	columns    []TableColumn
}

// isRowPosition returns whether a cell only describes the location of
// the row, meaning it should be ignored when comparing.
func (l *diffInputLine) isRowPosition(cell int) bool {
	return cell < len(l.columns) && l.columns[cell].RowPosition
}

// alignTableColumns pads cells of tables, so that all cells in the same
// column have the same width. This needs to be done after computing
// differences, as cells that were modified contain the text of both
// documents.
func alignTableColumns(lines []DiffLine) {
	getWidth := func(cell []DiffSegment) int {
		width := 0
		for _, segment := range cell {
			width += utf8.RuneCountInString(segment.Text)
		}
		return width
	}
	for len(lines) > 0 {
		// Successive rows having the same indentation level are
		// part of the same table.
		count := 1
		for count < len(lines) && lines[0].isTableRow && lines[count].isTableRow && lines[count].Indent == lines[0].Indent {
			count++
		}
		table := lines[:count]
		lines = lines[count:]

		var widths []int
		for _, line := range table {
			for i := range line.columns {
				if i >= len(widths) {
					widths = append(widths, 0)
				}
				widths[i] = max(widths[i], getWidth(line.Cells[i]))
			}
		}
		for _, line := range table {
			for i, column := range line.columns {
				count := widths[i] - getWidth(line.Cells[i])
				if count == 0 {
					continue
				}
				padding := []DiffSegment{{Segment: Segment{Text: strings.Repeat(" ", count)}}}
				if column.AlignRight {
					line.Cells[i] = slices.Concat(padding, line.Cells[i])
				} else if i < len(line.columns)-1 {
					line.Cells[i] = slices.Concat(line.Cells[i], padding)
				}
			}
		}
	}
}

// flattenBlocks converts blocks to a list of lines, in which every row
// of a table is a separate line. Headers of tables are discarded.
func flattenBlocks(blocks []Block) []diffInputLine {
	lines := make([]diffInputLine, 0, len(blocks))
	for _, block := range blocks {
		if block.Table == nil {
			lines = append(lines, diffInputLine{
				indent: block.Indent,
				cells:  [][]Segment{block.Segments},
			})
		} else {
			for _, row := range block.Table.Rows {
				line := diffInputLine{
					indent:     block.Indent,
					cells:      row,
					isTableRow: true,
				}
				if len(row) == len(block.Table.Columns) {
					line.columns = block.Table.Columns
				}
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// getComparisonKey returns a string that is equal for lines that should
// be considered to be identical. The objects to which lines link are
// taken into account, as these are not necessarily part of the text.
func (l *diffInputLine) getComparisonKey() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d", l.indent)
	for i, cell := range l.cells {
		sb.WriteByte('\n')
		if l.isRowPosition(i) {
			continue
		}
		for _, segment := range cell {
			fmt.Fprintf(&sb, "%q", segment.Text)
			if link := segment.Link; link != nil {
				fmt.Fprintf(&sb, "[%s %x %s]", link.Reference.Value, link.Reference.GetDecodingParameters(), link.ObjectType)
			}
		}
	}
	return sb.String()
}

// maximumDiffDistance is the maximum number of lines that may be
// removed and added for a minimal diff to be computed. The amount of
// memory needed is quadratic in this number.
const maximumDiffDistance = 2000

// getLongestCommonSubsequence returns the pairs of indices of the
// elements that two lists have in common, using Eugene Myers' "An O(ND)
// Difference Algorithm and Its Variations". If the lists are too
// different, only a common prefix and suffix are returned.
func getLongestCommonSubsequence(a, b []int) [][2]int {
	var matches [][2]int
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		matches = append(matches, [2]int{prefix, prefix})
		prefix++
	}
	endA, endB := len(a), len(b)
	for endA > prefix && endB > prefix && a[endA-1] == b[endB-1] {
		endA--
		endB--
	}

	middleA, middleB := a[prefix:endA], b[prefix:endB]
	for _, match := range getMiddleMatches(middleA, middleB) {
		matches = append(matches, [2]int{prefix + match[0], prefix + match[1]})
	}
	for i := range len(a) - endA {
		matches = append(matches, [2]int{endA + i, endB + i})
	}
	return matches
}

func getMiddleMatches(a, b []int) [][2]int {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}

	// For every distance, store the furthest position in a that can
	// be reached on diagonals -distance to distance.
	limit := min(len(a)+len(b), maximumDiffDistance)
	furthest := make([]int32, 2*limit+3)
	center := limit + 1
	var trace [][]int32
	for distance := 0; distance <= limit; distance++ {
		for diagonal := -distance; diagonal <= distance; diagonal += 2 {
			var x int
			if diagonal == -distance || (diagonal != distance && furthest[center+diagonal-1] < furthest[center+diagonal+1]) {
				x = int(furthest[center+diagonal+1])
			} else {
				x = int(furthest[center+diagonal-1]) + 1
			}
			for x < len(a) && x-diagonal < len(b) && a[x] == b[x-diagonal] {
				x++
			}
			furthest[center+diagonal] = int32(x)
			if x >= len(a) && x-diagonal >= len(b) {
				return backtrack(trace, len(a), len(b))
			}
		}
		trace = append(trace, slices.Clone(furthest[center-distance:center+distance+1]))
	}
	return nil
}

// backtrack reconstructs the path that was taken to reach the end of
// both lists. For every distance prior to reaching the end, the trace
// contains the furthest positions that were reached.
func backtrack(trace [][]int32, x, y int) [][2]int {
	var matches [][2]int
	for distance := len(trace); distance > 0; distance-- {
		previous := trace[distance-1]
		get := func(diagonal int) int {
			if index := diagonal + distance - 1; index >= 0 && index < len(previous) {
				return int(previous[index])
			}
			return -1
		}
		diagonal := x - y
		previousDiagonal := diagonal - 1
		if diagonal == -distance || (diagonal != distance && get(diagonal-1) < get(diagonal+1)) {
			previousDiagonal = diagonal + 1
		}
		previousX := get(previousDiagonal)
		previousY := previousX - previousDiagonal
		for x > previousX && y > previousY {
			x--
			y--
			matches = append(matches, [2]int{x, y})
		}
		x, y = previousX, previousY
	}
	for x > 0 && y > 0 {
		x--
		y--
		matches = append(matches, [2]int{x, y})
	}
	slices.Reverse(matches)
	return matches
}

func linksEqual(a, b *LinkTarget) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Reference == b.Reference && a.ObjectType == b.ObjectType
}

func appendSegments(out []DiffSegment, segments []Segment, operation DiffOperation) []DiffSegment {
	for _, segment := range segments {
		out = append(out, DiffSegment{Segment: segment, Operation: operation})
	}
	return out
}

// newDiffLine creates a line of which all text is part of the same
// documents.
func newDiffLine(operation DiffOperation, line diffInputLine) DiffLine {
	cells := make([][]DiffSegment, 0, len(line.cells))
	for i, cell := range line.cells {
		cellOperation := operation
		if line.isRowPosition(i) {
			cellOperation = DiffEqual
		}
		cells = append(cells, appendSegments(nil, cell, cellOperation))
	}
	return DiffLine{
		Operation:  operation,
		Indent:     line.indent,
		Cells:      cells,
		isTableRow: line.isTableRow,
		columns:    line.columns,
	}
}

// getCommonAffixes returns the sizes of the prefix and suffix that two
// strings have in common.
func getCommonAffixes(a, b string) (int, int) {
	prefix := 0
	for prefix < len(a) && prefix < len(b) {
		ra, size := utf8.DecodeRuneInString(a[prefix:])
		if rb, sizeB := utf8.DecodeRuneInString(b[prefix:]); ra != rb || size != sizeB {
			break
		}
		prefix += size
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix {
		ra, size := utf8.DecodeLastRuneInString(a[prefix : len(a)-suffix])
		if rb, sizeB := utf8.DecodeLastRuneInString(b[prefix : len(b)-suffix]); ra != rb || size != sizeB {
			break
		}
		suffix += size
	}
	return prefix, suffix
}

// isWordRune returns whether a character should be kept together with
// the ones next to it when displaying differences. Backslashes are
// included, so that escape sequences aren't split.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\\'
}

// alignAffixesToWords shrinks the prefix and suffix that two strings have
// in common, so that words are replaced as a whole. For example,
// replacing "true" by "false" is easier to read than replacing "tru" by
// "fals".
func alignAffixesToWords(a, b string, prefix, suffix int) (int, int) {
	startsWithWord := func(s string) bool {
		r, size := utf8.DecodeRuneInString(s)
		return size > 0 && isWordRune(r)
	}
	for prefix > 0 {
		r, size := utf8.DecodeLastRuneInString(a[:prefix])
		if !isWordRune(r) || (!startsWithWord(a[prefix:]) && !startsWithWord(b[prefix:])) {
			break
		}
		prefix -= size
	}
	endsWithWord := func(s string) bool {
		r, size := utf8.DecodeLastRuneInString(s)
		return size > 0 && isWordRune(r)
	}
	for suffix > 0 {
		r, size := utf8.DecodeRuneInString(a[len(a)-suffix:])
		if !isWordRune(r) || (!endsWithWord(a[:len(a)-suffix]) && !endsWithWord(b[:len(b)-suffix])) {
			break
		}
		suffix -= size
	}
	return prefix, suffix
}

func countWordRunes(s string) int {
	count := 0
	for _, r := range s {
		if isWordRune(r) {
			count++
		}
	}
	return count
}

func segmentsEqual(a, b Segment) bool {
	return a.Text == b.Text && linksEqual(a.Link, b.Link)
}

// embeddedReferenceRegexp matches references to objects that are part of
// other text. For example, paths of output files contain a reference to
// the configuration (e.g., "bazel-out/${reference}/bin/hello.txt").
var embeddedReferenceRegexp = regexp.MustCompile(`[A-Za-z0-9_-]{54}\.[A-Za-z0-9_-]*`)

// textsOnlyDifferInReferences returns whether two pieces of text are
// identical, except for the references contained in them.
func textsOnlyDifferInReferences(a, b string) bool {
	return embeddedReferenceRegexp.ReplaceAllLiteralString(a, "\x00") == embeddedReferenceRegexp.ReplaceAllLiteralString(b, "\x00")
}

// isReferenceReplacement returns whether two segments refer to objects of
// the same type, and are otherwise identical.
func isReferenceReplacement(a, b Segment) bool {
	if (a.Role != RoleReference || b.Role != RoleReference) && !textsOnlyDifferInReferences(a.Text, b.Text) {
		return false
	}
	if a.Link == nil || b.Link == nil {
		return a.Link == b.Link
	}
	return a.Link.ObjectType == b.Link.ObjectType
}

// diffTexts compares the text of two segments, disregarding the objects to
// which they link.
func diffTexts(out []DiffSegment, a, b Segment) []DiffSegment {
	appendText := func(segment Segment, text string, operation DiffOperation) {
		if text != "" {
			segment.Text = text
			out = append(out, DiffSegment{Segment: segment, Operation: operation})
		}
	}
	matchesA := embeddedReferenceRegexp.FindAllStringIndex(a.Text, -1)
	matchesB := embeddedReferenceRegexp.FindAllStringIndex(b.Text, -1)
	if textsOnlyDifferInReferences(a.Text, b.Text) {
		offset := 0
		for i, matchB := range matchesB {
			previous, current := a, b
			previous.Text = a.Text[matchesA[i][0]:matchesA[i][1]]
			current.Text = b.Text[matchB[0]:matchB[1]]
			if previous.Text != current.Text {
				appendText(b, b.Text[offset:matchB[0]], DiffEqual)
				out = append(out, DiffSegment{Segment: current, Operation: DiffModified, Previous: &previous})
				offset = matchB[1]
			}
		}
		appendText(b, b.Text[offset:], DiffEqual)
		return out
	}

	prefix, suffix := 0, 0
	if a.Role == b.Role {
		prefix, suffix = getCommonAffixes(a.Text, b.Text)
		prefix, suffix = alignAffixesToWords(a.Text, b.Text, prefix, suffix)
		// Don't split references.
		for _, side := range []struct {
			text    string
			matches [][]int
		}{{a.Text, matchesA}, {b.Text, matchesB}} {
			for _, match := range side.matches {
				if prefix > match[0] && prefix < match[1] {
					prefix = match[0]
				}
				if start := len(side.text) - suffix; start > match[0] && start < match[1] {
					suffix = len(side.text) - match[1]
				}
			}
		}
	}
	appendText(b, b.Text[:prefix], DiffEqual)
	appendText(a, a.Text[prefix:len(a.Text)-suffix], DiffRemoved)
	appendText(b, b.Text[prefix:len(b.Text)-suffix], DiffAdded)
	appendText(b, b.Text[len(b.Text)-suffix:], DiffEqual)
	return out
}

// diffSegments compares two segments that are at the same position.
func diffSegments(out []DiffSegment, a, b Segment) []DiffSegment {
	if segmentsEqual(a, b) {
		return append(out, DiffSegment{Segment: b})
	}
	isReference := func(segment Segment) bool {
		return segment.Role == RoleReference || (segment.Link != nil && countWordRunes(segment.Text) == 0)
	}
	if a.Text == b.Text || (isReference(a) && isReference(b)) {
		// Only the objects differ. If the text also differs, it
		// doesn't contain any information, except for the
		// reference itself.
		return append(out, DiffSegment{Segment: b, Operation: DiffModified, Previous: &a})
	}
	out = diffTexts(out, a, b)
	if a.Link != nil && b.Link != nil && !linksEqual(a.Link, b.Link) {
		a.Text, b.Text = "", ""
		out = append(out, DiffSegment{Segment: b, Operation: DiffModified, Previous: &a})
	}
	return out
}

// getCommonSegments returns the number of segments at the start and end
// that two cells have in common.
func getCommonSegments(a, b []Segment) (int, int) {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && segmentsEqual(a[prefix], b[prefix]) {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && segmentsEqual(a[len(a)-suffix-1], b[len(b)-suffix-1]) {
		suffix++
	}
	return prefix, suffix
}

// minimumLineSimilarity is the similarity lines need to have to be
// displayed as a single line that was modified. It is low enough for
// lines containing the same field with completely different values.
const minimumLineSimilarity = 0.5

// getLineSimilarity returns to what extent two lines resemble each other
// as a number between zero and one, and the number of segments containing
// words on which this is based. Every segment has the same weight, so
// that long values don't cause names of fields to be disregarded.
func getLineSimilarity(a, b *diffInputLine) (float64, int) {
	if a.indent != b.indent || len(a.cells) != len(b.cells) {
		return 0, math.MaxInt
	}
	total, anyEqual := 0, false
	score := 0.0
	add := func(sa, sb Segment) {
		equal := segmentsEqual(sa, sb)
		anyEqual = anyEqual || equal
		words := max(countWordRunes(sa.Text), countWordRunes(sb.Text))
		if words == 0 {
			return
		}
		total++
		if equal {
			score++
		} else if isReferenceReplacement(sa, sb) {
			score += minimumLineSimilarity
		} else if sa.Link == nil && sb.Link == nil {
			prefix, suffix := getCommonAffixes(sa.Text, sb.Text)
			score += float64(countWordRunes(sa.Text[:prefix])+countWordRunes(sa.Text[len(sa.Text)-suffix:])) / float64(words)
		}
	}
	for i, cellA := range a.cells {
		cellB := b.cells[i]
		if a.isRowPosition(i) && b.isRowPosition(i) {
			continue
		}
		if len(cellA) == len(cellB) {
			for j := range cellA {
				add(cellA[j], cellB[j])
			}
			continue
		}
		prefix, suffix := getCommonSegments(cellA, cellB)
		for _, segment := range slices.Concat(cellA[:prefix], cellA[len(cellA)-suffix:]) {
			add(segment, segment)
		}
		countWords := func(segments []Segment) int {
			count := 0
			for _, segment := range segments {
				if countWordRunes(segment.Text) > 0 {
					count++
				}
			}
			return count
		}
		total += max(
			countWords(cellA[prefix:len(cellA)-suffix]),
			countWords(cellB[prefix:len(cellB)-suffix]),
		)
	}
	if total == 0 {
		// Lines only consisting of punctuation.
		if anyEqual {
			return 1, 0
		}
		return 0, 0
	}
	return score / float64(total), total
}

// maximumLineComparisons is the maximum number of pairs of lines to
// compare to determine which lines of a sequence were modified.
const maximumLineComparisons = 1 << 14

// pairModifiedLines determines which lines that were removed resemble
// ones that were added in their place. It returns the indices of the
// lines, in increasing order.
func pairModifiedLines(removed, added []diffInputLine) [][2]int {
	if len(removed) == 1 && len(added) == 1 {
		// If a line consists of just a single value, there is no
		// doubt that it was replaced.
		if similarity, total := getLineSimilarity(&removed[0], &added[0]); similarity >= minimumLineSimilarity || total <= 1 {
			return [][2]int{{0, 0}}
		}
		return nil
	}

	var pairs [][2]int
	if len(removed)*len(added) > maximumLineComparisons {
		for i := range min(len(removed), len(added)) {
			if similarity, _ := getLineSimilarity(&removed[i], &added[i]); similarity >= minimumLineSimilarity {
				pairs = append(pairs, [2]int{i, i})
			}
		}
		return pairs
	}

	// Pick the pairs for which the sum of similarities is maximal.
	similarities := make([][]float64, len(removed))
	best := make([][]float64, len(removed)+1)
	best[len(removed)] = make([]float64, len(added)+1)
	for i := len(removed) - 1; i >= 0; i-- {
		similarities[i] = make([]float64, len(added))
		best[i] = make([]float64, len(added)+1)
		for j := len(added) - 1; j >= 0; j-- {
			best[i][j] = max(best[i+1][j], best[i][j+1])
			if similarity, _ := getLineSimilarity(&removed[i], &added[j]); similarity >= minimumLineSimilarity {
				similarities[i][j] = similarity
				best[i][j] = max(best[i][j], similarity+best[i+1][j+1])
			}
		}
	}
	for i, j := 0, 0; i < len(removed) && j < len(added); {
		if similarity := similarities[i][j]; similarity > 0 && best[i][j] == similarity+best[i+1][j+1] {
			pairs = append(pairs, [2]int{i, j})
			i++
			j++
		} else if best[i][j] == best[i+1][j] {
			i++
		} else {
			j++
		}
	}
	return pairs
}

// diffModifiedLine merges two lines that resemble each other into a
// single one. It returns whether these only differ in the objects they
// reference.
func diffModifiedLine(a, b diffInputLine) (DiffLine, bool) {
	line := DiffLine{
		Operation:  DiffModified,
		Indent:     b.indent,
		isTableRow: b.isTableRow,
		columns:    b.columns,
	}
	onlyReferencesDiffer := true
	for i, cellA := range a.cells {
		cellB := b.cells[i]
		var segments []DiffSegment
		if a.isRowPosition(i) && b.isRowPosition(i) {
			segments = appendSegments(segments, cellB, DiffEqual)
		} else if len(cellA) == len(cellB) {
			for j := range cellA {
				segments = diffSegments(segments, cellA[j], cellB[j])
				onlyReferencesDiffer = onlyReferencesDiffer && (segmentsEqual(cellA[j], cellB[j]) || isReferenceReplacement(cellA[j], cellB[j]))
			}
		} else {
			onlyReferencesDiffer = false
			prefix, suffix := getCommonSegments(cellA, cellB)
			segments = appendSegments(segments, cellB[:prefix], DiffEqual)
			segments = appendSegments(segments, cellA[prefix:len(cellA)-suffix], DiffRemoved)
			segments = appendSegments(segments, cellB[prefix:len(cellB)-suffix], DiffAdded)
			segments = appendSegments(segments, cellB[len(cellB)-suffix:], DiffEqual)
		}
		line.Cells = append(line.Cells, segments)
	}
	return line, onlyReferencesDiffer
}

// NewDiff computes the differences between two documents that have been
// laid out. To obtain diffs that are as small as possible, documents
// should be laid out with LayoutOptions.BreakGroups set.
func NewDiff(a, b []Block) Diff {
	linesA, linesB := flattenBlocks(a), flattenBlocks(b)
	identifiers := map[string]int{}
	getIdentifiers := func(lines []diffInputLine) []int {
		out := make([]int, 0, len(lines))
		for i := range lines {
			key := lines[i].getComparisonKey()
			identifier, ok := identifiers[key]
			if !ok {
				identifier = len(identifiers)
				identifiers[key] = identifier
			}
			out = append(out, identifier)
		}
		return out
	}
	matches := getLongestCommonSubsequence(getIdentifiers(linesA), getIdentifiers(linesB))

	var diff Diff
	onlyReferencesDiffer := true
	indexA, indexB := 0, 0
	for _, match := range append(matches, [2]int{len(linesA), len(linesB)}) {
		// Lines between matches have been replaced. Merge the ones
		// that resemble each other, so that only the text that
		// differs needs to be displayed twice.
		removed, added := linesA[indexA:match[0]], linesB[indexB:match[1]]
		removedIndex, addedIndex := 0, 0
		appendUnpaired := func(removedEnd, addedEnd int) {
			for ; removedIndex < removedEnd; removedIndex++ {
				diff.Lines = append(diff.Lines, newDiffLine(DiffRemoved, removed[removedIndex]))
				diff.RemovedCount++
			}
			for ; addedIndex < addedEnd; addedIndex++ {
				diff.Lines = append(diff.Lines, newDiffLine(DiffAdded, added[addedIndex]))
				diff.AddedCount++
			}
		}
		for _, pair := range pairModifiedLines(removed, added) {
			appendUnpaired(pair[0], pair[1])
			line, onlyReferences := diffModifiedLine(removed[pair[0]], added[pair[1]])
			diff.Lines = append(diff.Lines, line)
			diff.ModifiedCount++
			onlyReferencesDiffer = onlyReferencesDiffer && onlyReferences
			removedIndex, addedIndex = pair[0]+1, pair[1]+1
		}
		appendUnpaired(len(removed), len(added))

		if match[1] < len(linesB) {
			diff.Lines = append(diff.Lines, newDiffLine(DiffEqual, linesB[match[1]]))
		}
		indexA, indexB = match[0]+1, match[1]+1
	}
	alignTableColumns(diff.Lines)
	diff.OnlyReferencesDiffer = onlyReferencesDiffer && diff.ModifiedCount > 0 && diff.RemovedCount == 0 && diff.AddedCount == 0
	return diff
}

// HasChanges returns whether the documents differ from each other.
func (d *Diff) HasChanges() bool {
	return d.RemovedCount > 0 || d.AddedCount > 0 || d.ModifiedCount > 0
}

// DiffHunk is a sequence of consecutive lines of a diff.
type DiffHunk struct {
	// The number of unchanged lines before this hunk that have been
	// left out.
	SkippedCount int
	Lines        []DiffLine
}

// GetHunks returns the lines that differ, together with a number of
// unchanged lines surrounding them. The lines enclosing the ones that
// differ (i.e., ones that precede them and have a lower indentation
// level) are included as well, as it would otherwise be unclear to
// which part of the document they belong.
//
// If the document ends with lines that have been left out, the final
// hunk contains no lines.
func (d *Diff) GetHunks(contextCount int) []DiffHunk {
	visible := make([]bool, len(d.Lines))
	var enclosing []int
	for i, line := range d.Lines {
		for len(enclosing) > 0 && d.Lines[enclosing[len(enclosing)-1]].Indent >= line.Indent {
			enclosing = enclosing[:len(enclosing)-1]
		}
		if line.Operation != DiffEqual {
			for j := max(0, i-contextCount); j < min(len(d.Lines), i+contextCount+1); j++ {
				visible[j] = true
			}
			for _, j := range enclosing {
				visible[j] = true
			}
		}
		enclosing = append(enclosing, i)
	}

	var hunks []DiffHunk
	skipped := 0
	for i, line := range d.Lines {
		if !visible[i] {
			skipped++
			continue
		}
		if len(hunks) == 0 || skipped > 0 {
			hunks = append(hunks, DiffHunk{SkippedCount: skipped})
			skipped = 0
		}
		hunk := &hunks[len(hunks)-1]
		hunk.Lines = append(hunk.Lines, line)
	}
	if skipped > 0 {
		hunks = append(hunks, DiffHunk{SkippedCount: skipped})
	}
	return hunks
}
