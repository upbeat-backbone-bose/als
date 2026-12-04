package config

import (
	"math"
	"strconv"
	"testing"
)

// TestParseSize covers the human-readable byte size parser.
//
// The overflow rows matter: the previous implementation multiplied first
// and checked afterwards, so "16777217TB" wrapped to exactly 1 TiB -- a
// positive number that passed the "> 0" sanity check and would have been
// served as a terabyte-sized response.
func TestParseSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    int64
		wantErr bool
	}{
		// Valid sizes
		{name: "1 KB", input: "1KB", want: 1024},
		{name: "100 KB", input: "100KB", want: 102400},
		{name: "1 MB", input: "1MB", want: 1024 * 1024},
		{name: "10 MB", input: "10MB", want: 10 * 1024 * 1024},
		{name: "1 GB", input: "1GB", want: 1024 * 1024 * 1024},
		{name: "1 TB", input: "1TB", want: 1024 * 1024 * 1024 * 1024},

		// Zero is rejected: a 0-byte response would make the downstream
		// speed measurement divide by zero and Content-Length: 0 is
		// meaningless.
		{name: "0 KB rejected", input: "0KB", wantErr: true},
		{name: "0 MB rejected", input: "0MB", wantErr: true},

		// Invalid formats
		{name: "empty", input: "", wantErr: true},
		{name: "no unit", input: "1024", wantErr: true},
		{name: "unknown unit", input: "1XB", wantErr: true},
		{name: "lowercase unit not supported", input: "1mb", wantErr: true},
		{name: "mixed case unit", input: "1Mb", wantErr: true},
		{name: "trailing whitespace", input: "1MB ", wantErr: true},
		{name: "leading whitespace", input: " 1MB", wantErr: true},
		{name: "negative number rejected by regex", input: "-1MB", wantErr: true},
		{name: "plus sign rejected by regex", input: "+1MB", wantErr: true},
		{name: "decimal rejected by regex", input: "1.5MB", wantErr: true},
		{name: "trailing garbage", input: "1MBfoo", wantErr: true},

		// Overflow: the check happens BEFORE the multiplication.
		{name: "TB value that wraps to 1 TiB", input: "16777217TB", wantErr: true},
		{name: "GB value that wraps", input: "9007199254740993GB", wantErr: true},
		{name: "largest valid TB", input: "8388607TB", want: 8388607 * 1024 * 1024 * 1024 * 1024},
		{name: "first invalid TB", input: "8388608TB", wantErr: true},
		{name: "number does not fit in int64", input: "99999999999999999999999999KB", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := ParseSize(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseSize(%q) = %d; want an error", tt.input, got)
				}
				if got != 0 {
					t.Errorf("ParseSize(%q) = %d on error; want 0", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSize(%q): unexpected error: %v", tt.input, err)
			}
			if got != tt.want {
				t.Errorf("ParseSize(%q) = %d; want %d", tt.input, got, tt.want)
			}
		})
	}
}

// FuzzParseSize guards the parser against inputs that slip past the regex
// or produce a byte count that does not match the label.
//
// The oracle recomputes the expected count from the label itself, so the
// target fails against a parser that multiplies before it checks: the
// pre-fix implementation returned the wrapped value for "16777217TB"
// (exactly 1 TiB) and the old assertion -- "positive or zero" -- was happy
// with it.
func FuzzParseSize(f *testing.F) {
	f.Add("1MB")
	f.Add("1GB")
	f.Add("0KB")
	f.Add("16777217TB")
	f.Add("")

	f.Fuzz(func(t *testing.T, input string) {
		got, err := ParseSize(input)
		if err != nil {
			if got != 0 {
				t.Errorf("ParseSize(%q) = %d on error; want 0", input, got)
			}
			return
		}
		if got <= 0 {
			t.Errorf("ParseSize(%q) = %d; want a positive byte count", input, got)
		}

		// A successful parse must be the label's own value.
		matches := sizePattern.FindStringSubmatch(input)
		if matches == nil {
			t.Fatalf("ParseSize(%q) = %d without an error, but the label does not match the pattern", input, got)
		}
		num, convErr := strconv.ParseInt(matches[1], 10, 64)
		if convErr != nil {
			t.Fatalf("ParseSize(%q) = %d without an error, but the number does not fit in an int64", input, got)
		}
		unit, ok := unitBytes[matches[2]]
		if !ok {
			t.Fatalf("ParseSize(%q) = %d without an error, but the unit %q is unknown", input, got, matches[2])
		}
		// The overflow check must happen before the multiplication, so an
		// input that cannot be represented has to be rejected.
		if num > math.MaxInt64/unit {
			t.Errorf("ParseSize(%q) = %d; the value overflows int64 and must be rejected", input, got)
			return
		}
		if want := num * unit; got != want {
			t.Errorf("ParseSize(%q) = %d; want %d", input, got, want)
		}
	})
}
