package target

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseSize reads the sizes a human writes in a marker file: "128G", "8 GiB",
// "500M", "1.5T", or a bare byte count.
//
// An empty string is 0 and is not an error — capacity_hint and reserve are both
// optional, and a marker that omits them is the ordinary case.
//
// K/M/G/T are read as 1024-based, which is what someone writing "8G" for a
// reserve means: they are thinking about the number the file manager shows
// them, not about disk-vendor gigabytes. The explicit "GiB" spelling is
// accepted for the same value so nobody has to guess which the tool wanted.
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	orig := s
	s = strings.TrimSuffix(strings.TrimSuffix(s, "B"), "b")
	s = strings.TrimSuffix(s, "i")
	s = strings.TrimSuffix(s, "I")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("%q is not a size", orig)
	}

	mult := int64(1)
	switch last := s[len(s)-1]; last {
	case 'K', 'k':
		mult = 1 << 10
	case 'M', 'm':
		mult = 1 << 20
	case 'G', 'g':
		mult = 1 << 30
	case 'T', 't':
		mult = 1 << 40
	case 'P', 'p':
		mult = 1 << 50
	}
	if mult > 1 {
		s = strings.TrimSpace(s[:len(s)-1])
	}
	if s == "" {
		return 0, fmt.Errorf("%q is not a size", orig)
	}

	// Integers exactly; fractions only where a float can represent them
	// without surprising anyone, which at these magnitudes it can.
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n < 0 {
			return 0, fmt.Errorf("%q is negative", orig)
		}
		if mult > 1 && n > (1<<62)/mult {
			return 0, fmt.Errorf("%q is too large", orig)
		}
		return n * mult, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a size (try 128G, 8 GiB or a byte count)", orig)
	}
	if f < 0 {
		return 0, fmt.Errorf("%q is negative", orig)
	}
	v := f * float64(mult)
	if v > float64(1<<62) {
		return 0, fmt.Errorf("%q is too large", orig)
	}
	return int64(v), nil
}
