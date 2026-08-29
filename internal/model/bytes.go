package model

import "fmt"

// Bytes formats a size the way someone deciding what to delete wants to read
// it: two significant figures is plenty, and the unit matters more than the
// digits.
//
// It lives here, at the bottom of the stack, because every layer above needs to
// state a size to a person — the renderers, and the drivers reporting what a
// failed download left behind.
func Bytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	v := float64(n) / float64(div)
	format := "%.1f %ciB"
	if v >= 10 {
		format = "%.0f %ciB"
	}
	return fmt.Sprintf(format, v, "KMGTPE"[exp])
}
