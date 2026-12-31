package protorecord

// ListCursor iterates the elements of a List in the order in which they
// are stored. As each element ends where the next one starts, this only
// requires every integer in the header to be read once, whereas
// accessing elements by index requires two of them to be read for
// almost every element.
//
// The zero value is a cursor of an empty list.
type ListCursor struct {
	list List
	// The index of the next element, and the offset at which its
	// payload starts, relative to the start of the list.
	index int
	start int
}

// Cursor returns a cursor that is positioned at the first element of
// the list.
func (l List) Cursor() ListCursor {
	return ListCursor{list: l, start: l.count * l.width}
}

// Next returns the region of the payload of the next element, and
// advances the cursor. If no elements remain, it returns false.
func (c *ListCursor) Next() (Region, bool) {
	if c.index >= c.list.count {
		return Region{}, false
	}
	c.index++
	start, end := c.start, int(c.list.region.span.length)
	if c.index < c.list.count {
		end = c.list.elementStart(c.index)
	}
	c.start = end
	return c.list.region.nested(newSpan(start, end)), true
}
