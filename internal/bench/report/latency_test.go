package report

import (
	"testing"
	"time"
)

func TestLatencyMergeAndInvalid(t *testing.T) {
	l := NewLatencies(2)
	l.Record(0, Response, time.Millisecond)
	l.Record(1, Response, 2*time.Millisecond)
	l.Record(1, Response, -1)
	v := l.Snapshot()
	if v.Response.Count != 2 || v.Response.P99US < 2000 || v.Invalid != 1 {
		t.Fatalf("%+v", v)
	}
}

func TestHistogramExportOwnershipAndInvalidShape(t *testing.T) {
	l := NewLatencies(1)
	l.Record(0, Response, time.Millisecond)
	first := l.Snapshot()
	first.Histograms[Response].Counts[0] = 100
	current := l.Snapshot()
	if current.Response.Count != 1 {
		t.Fatal("导出桶共享内部内存")
	}
	current.Histograms[Response].Counts[0] = -1
	if _, err := MergeLatencies([]LatencyResult{current}); err == nil {
		t.Fatal("接受负桶计数")
	}
}
