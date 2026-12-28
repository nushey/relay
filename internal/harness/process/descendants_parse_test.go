package process

import (
	"slices"
	"testing"
)

func TestParseDescendants(t *testing.T) {
	for _, test := range []struct {
		name   string
		root   int
		output string
		want   []int
	}{
		{"empty output", 10, "", nil},
		{"root without children", 10, "10 1\n11 1\n", nil},
		{"root absent", 99, "10 1\n11 10\n", nil},
		{"direct children", 10, "10 1\n11 10\n12 10\n13 1\n", []int{11, 12}},
		{"multiple levels", 10, "10 1\n11 10\n12 11\n13 12\n14 10\n20 1\n21 20\n", []int{11, 14, 12, 13}},
		{"children listed before parents", 10, "13 12\n12 11\n11 10\n10 1\n", []int{11, 12, 13}},
		{"padding, blank lines and carriage returns", 10, "\n   10     1\r\n\t11\t10  \r\n\r\n  12    11", []int{11, 12}},
		{"malformed lines", 10, "PID PPID\n11\n12 10 extra\nx 10\n13 y\n99999999999999999999 10\n14 10\n", []int{14}},
		{"non-positive pids", 10, "0 10\n-1 10\n11 10\n", []int{11}},
		{"self-parented root", 10, "10 10\n11 10\n", []int{11}},
		{"self-parented process outside the tree", 10, "0 0\n1 0\n5 5\n11 10\n", []int{11}},
		{"cycle through the root", 10, "10 12\n11 10\n12 11\n", []int{11, 12}},
		{"cycle below the root", 10, "11 10\n12 11\n11 12\n", []int{11, 12}},
		{"repeated lines", 10, "11 10\n11 10\n12 11\n", []int{11, 12}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := parseDescendants(test.root, test.output); !slices.Equal(got, test.want) {
				t.Fatalf("parseDescendants(%d, %q) = %v, want %v", test.root, test.output, got, test.want)
			}
		})
	}
}
