package billing

import (
	"math"
	"testing"
)

func TestBillingCostBounds(t *testing.T) {
	for _, e := range []Evidence{{Kind: Known, Input: MaxTokens, Output: 1}, {Kind: Known, Input: -1, Output: 1}} {
		if e.valid(false) {
			t.Fatalf("accepted invalid usage %+v", e)
		}
	}
	for _, rates := range [][2]int64{{math.MaxInt64, 1}, {1, math.MaxInt64}, {-1, 2}} {
		if _, ok := cost(Evidence{Input: 1, Output: 2}, rates[0], rates[1]); ok {
			t.Fatalf("accepted invalid or overflowing price %v", rates)
		}
	}
	if got, ok := cost(Evidence{Input: 1, Output: 2}, 2, 8); !ok || got != 18 {
		t.Fatalf("cost=%d, valid=%t", got, ok)
	}
}
