package rawhistory

import (
	"testing"
	"time"
)

func TestShouldCapture(t *testing.T) {
	recent, expired := time.Now().UnixMilli(), time.Now().Add(-Window-time.Hour).UnixMilli()
	if ShouldCapture(t.Context(), recent) {
		t.Fatal("captured without a request")
	}
	if ctx := WithCapture(t.Context()); !ShouldCapture(ctx, recent) || ShouldCapture(ctx, expired) {
		t.Fatal("capture must follow the replay window")
	}
	var none *Deferral
	if none.Skipped() {
		t.Fatal("an immediate capture is never skipped")
	}
	d := &Deferral{}
	ctx := WithDeferredCapture(t.Context(), d)
	if ShouldCapture(ctx, expired) || d.Skipped() {
		t.Fatal("an ineligible capture was reported as skipped")
	}
	if ShouldCapture(ctx, recent) || !d.Skipped() {
		t.Fatal("a deferred capture was not reported as skipped")
	}
}
