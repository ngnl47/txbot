package report

import (
	"fmt"
	hdr "github.com/HdrHistogram/hdrhistogram-go"
	"math"
	"sync"
	"time"
)

const (
	Schedule        = 0
	Send            = 1
	Response        = 2
	PlannedResponse = 3
)

type latencyShard struct {
	mu      sync.Mutex
	hist    [4]*hdr.Histogram
	invalid int64
}

// Latencies 按发起方分片，避免所有会话争用一把统计锁。精度三位有效数字，单位微秒。
type Latencies struct{ shards []latencyShard }
type LatencySummary struct {
	Count int64 `json:"count"`
	P99US int64 `json:"p99Us"`
	MaxUS int64 `json:"maxUs"`
}
type LatencyResult struct {
	// Histograms 保存可合并的桶计数，不能用分片 P99 替代。
	Histograms                                [4]*hdr.Snapshot `json:"histograms"`
	Schedule, Send, Response, PlannedResponse LatencySummary
	Invalid                                   int64
}

func NewLatencies(shards int) *Latencies {
	l := &Latencies{shards: make([]latencyShard, shards)}
	for i := range l.shards {
		for k := range l.shards[i].hist {
			l.shards[i].hist[k] = hdr.New(1, int64(time.Minute/time.Microsecond), 3)
		}
	}
	return l
}
func (l *Latencies) Record(session int64, kind int, d time.Duration) {
	s := &l.shards[session%int64(len(l.shards))]
	s.mu.Lock()
	defer s.mu.Unlock()
	if d < 0 || s.hist[kind].RecordValue(max(1, d.Microseconds())) != nil {
		s.invalid++
	}
}
func (l *Latencies) Snapshot() LatencyResult {
	var combined [4]*hdr.Histogram
	for i := range combined {
		combined[i] = hdr.New(1, int64(time.Minute/time.Microsecond), 3)
	}
	var r LatencyResult
	for i := range l.shards {
		s := &l.shards[i]
		s.mu.Lock()
		r.Invalid += s.invalid
		for k, h := range s.hist {
			r.Invalid += combined[k].Merge(h)
		}
		s.mu.Unlock()
	}
	result := []*LatencySummary{&r.Schedule, &r.Send, &r.Response, &r.PlannedResponse}
	for i, h := range combined {
		*result[i] = LatencySummary{h.TotalCount(), h.ValueAtQuantile(99), h.Max()}
		r.Histograms[i] = h.Export()
	}
	return r
}

// MergeLatencies 校验外部桶数据后重新计算摘要，不信任文件中的 P99。
func MergeLatencies(results []LatencyResult) (LatencyResult, error) {
	l := NewLatencies(1)
	for _, r := range results {
		if r.Invalid < 0 || r.Invalid > math.MaxInt64-l.shards[0].invalid {
			return LatencyResult{}, fmt.Errorf("无效直方图错误计数")
		}
		l.shards[0].invalid += r.Invalid
		for k, s := range r.Histograms {
			h := l.shards[0].hist[k]
			shape := h.Export()
			if s == nil || s.LowestTrackableValue != shape.LowestTrackableValue || s.HighestTrackableValue != shape.HighestTrackableValue || s.SignificantFigures != shape.SignificantFigures || len(s.Counts) != len(shape.Counts) {
				return LatencyResult{}, fmt.Errorf("直方图参数或桶长度不一致")
			}
			total := int64(0)
			for _, n := range s.Counts {
				if n < 0 || n > math.MaxInt64-total {
					return LatencyResult{}, fmt.Errorf("无效直方图桶计数")
				}
				total += n
			}
			if total > math.MaxInt64-h.TotalCount() {
				return LatencyResult{}, fmt.Errorf("直方图合并溢出")
			}
			if h.Merge(hdr.Import(s)) != 0 {
				return LatencyResult{}, fmt.Errorf("直方图合并丢失样本")
			}
		}
	}
	return l.Snapshot(), nil
}
