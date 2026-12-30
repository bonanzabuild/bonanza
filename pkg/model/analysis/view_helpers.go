package analysis

// ptrTo returns a pointer to a copy of a value.
func ptrTo[T any](v T) *T {
	return &v
}
