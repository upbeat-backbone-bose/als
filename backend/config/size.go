package config

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

// sizePattern matches a human-readable byte size: a positive integer
// followed by a binary unit. The unit is case-sensitive on purpose
// ("1MB" is accepted, "1mb" is not) so a typo fails loudly instead of
// silently changing the value.
var sizePattern = regexp.MustCompile(`^(\d+)(KB|MB|GB|TB)$`)

// unitBytes maps a size suffix to its byte count.
var unitBytes = map[string]int64{
	"KB": 1024,
	"MB": 1024 * 1024,
	"GB": 1024 * 1024 * 1024,
	"TB": 1024 * 1024 * 1024 * 1024,
}

// ParseSize converts a human-readable byte size ("512KB", "1GB", "2TB")
// into a byte count.
//
// The conversion is overflow-safe: the numeric part is checked against the
// unit BEFORE the multiplication, so a value that does not fit in an int64
// is rejected instead of wrapping around. Multiplying first and checking
// afterwards is not safe -- "16777217TB" wraps to exactly 1 TiB, a positive
// number that would pass a "> 0" sanity check and be served as a
// terabyte-sized response.
func ParseSize(size string) (int64, error) {
	matches := sizePattern.FindStringSubmatch(size)
	if matches == nil {
		return 0, fmt.Errorf("invalid size format")
	}

	num, err := strconv.ParseInt(matches[1], 10, 64)
	if err != nil {
		return 0, err
	}

	unit, ok := unitBytes[matches[2]]
	if !ok {
		return 0, fmt.Errorf("invalid size format")
	}

	// A zero-byte response would make the downstream speed measurement
	// divide by zero and Content-Length: 0 is meaningless.
	if num <= 0 {
		return 0, fmt.Errorf("size must be positive")
	}

	// Overflow check before the multiplication, not after.
	if num > math.MaxInt64/unit {
		return 0, fmt.Errorf("size %q overflows int64", size)
	}

	return num * unit, nil
}
