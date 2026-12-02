package meshcentral

import (
	"math"
	"testing"
)

func TestSumAllocation(t *testing.T) {
	n, ok := sumAllocation(4, 10)
	if !ok || n != 14 {
		t.Fatalf("small sum: got %d ok=%v", n, ok)
	}
	if _, ok := sumAllocation(math.MaxInt, 4); ok {
		t.Fatal("expected overflow when adding 4 to MaxInt")
	}
	if _, ok := sumAllocation(math.MaxInt-3, 4); ok {
		t.Fatal("expected overflow when the sum exceeds MaxInt")
	}
	n, ok = sumAllocation(math.MaxInt-4, 4)
	if !ok || n != math.MaxInt {
		t.Fatalf("exact MaxInt: got %d ok=%v", n, ok)
	}
	if _, ok := sumAllocation(-1, 4); ok {
		t.Fatal("expected rejection of a negative base")
	}
	if _, ok := sumAllocation(4, -1); ok {
		t.Fatal("expected rejection of a negative extra")
	}
}
