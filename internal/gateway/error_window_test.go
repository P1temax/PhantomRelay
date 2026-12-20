package gateway

import "testing"

func TestErrorWindowRollingStatsAndReset(t *testing.T) {
	w := NewErrorWindow()
	for i := 0; i < 4; i++ {
		w.Record(true)
	}
	for i := 0; i < 6; i++ {
		w.Record(false)
	}
	total, errs, rate := w.Stats()
	if total != 10 || errs != 6 || rate < 0.59 || rate > 0.61 {
		t.Fatalf("unexpected ErrorWindow stats: total=%d errs=%d rate=%.2f", total, errs, rate)
	}

	w.Reset()
	total, errs, rate = w.Stats()
	if total != 0 || errs != 0 || rate != 0 {
		t.Fatalf("expected zeroed window after Reset, got total=%d errs=%d rate=%.2f", total, errs, rate)
	}
}
