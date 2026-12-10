package live

import (
	"testing"
	"time"

	"github.com/jaksonkallio/civilization-simulator/web/internal/ingest"
)

func TestTrails(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tr := NewTrails(5 * time.Minute)
	tr.now = func() time.Time { return now }
	pt := func(uid string, secsAgo int, x float64) ingest.TrailPoint {
		return ingest.TrailPoint{PlayerUID: uid, X: x, At: now.Add(-time.Duration(secsAgo) * time.Second)}
	}
	tr.RecordTrail("w", []ingest.TrailPoint{
		pt("a", 400, 1), // older than five minutes: pruned
		pt("a", 20, 2),
		pt("a", 10, 3),
		pt("a", 15, 99), // out of order (a retried batch): ignored
		pt("a", 5, 4),
		pt("b", 600, 1), // b has nothing recent: dropped entirely
	})
	got := tr.Recent("w")
	if len(got["a"]) != 3 || got["a"][0].X != 2 || got["a"][2].X != 4 {
		t.Errorf("a's trail = %+v, want x 2, 3, 4", got["a"])
	}
	if _, ok := got["b"]; ok {
		t.Error("b should have been pruned")
	}
	if len(tr.Recent("other-world")) != 0 {
		t.Error("worlds must not share trails")
	}
}
