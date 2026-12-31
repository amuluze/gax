package sdk

import (
	"context"
	"testing"
)

// TestModelRequestSlotsFollowContractDefault pins go-kernel §5.2: the Runtime
// model-request semaphore defaults to 32 and honours larger explicit values.
func TestModelRequestSlotsFollowContractDefault(t *testing.T) {
	cases := []struct {
		opt  int
		want int
	}{{0, 32}, {40, 40}, {8, 8}}
	for _, tc := range cases {
		r, err := New(context.Background(), Options{OfflineDemo: true, MaxModelRequestsPerRuntime: tc.opt})
		if err != nil {
			t.Fatalf("New(MaxModelRequestsPerRuntime=%d): %v", tc.opt, err)
		}
		rt, ok := r.(*runtime)
		if !ok {
			t.Fatalf("New returned %T, want *runtime", r)
		}
		if got := cap(rt.cfg.Loop.Slots); got != tc.want {
			t.Fatalf("MaxModelRequestsPerRuntime=%d slots cap = %d, want %d", tc.opt, got, tc.want)
		}
		if err := r.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
}
