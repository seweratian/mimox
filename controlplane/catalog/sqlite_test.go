package catalog

import "testing"

func TestBorrowIDUsesDecimalUnlessHex(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  int64
	}{{"08", 8}, {"010", 10}, {"0x10", 16}} {
		if got, err := borrowID(tc.input); err != nil || got != tc.want {
			t.Errorf("borrow source %q = %d, %v; want %d", tc.input, got, err, tc.want)
		}
	}
}
