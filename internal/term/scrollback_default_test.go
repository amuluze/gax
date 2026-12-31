package term

import "testing"

// TestDefaultScrollbackMatchesContract pins the go-kernel §5.2 default (10000).
func TestDefaultScrollbackMatchesContract(t *testing.T) {
	if DefaultScrollback != 10000 {
		t.Fatalf("DefaultScrollback = %d, want 10000", DefaultScrollback)
	}
}
