package runfile

import (
	"strings"
	"testing"
	"time"

	"github.com/ngnl47/txbot/internal/bench/report"
)

func manifest() Manifest {
	return Manifest{LoginURL: "http://127.0.0.1:9102", ServerID: 1001, Version: 1, RunID: "test", AccountPrefix: "test", Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Sessions: 100, Seconds: 1, UpRate: 20, DownRate: 50, MaxPending: 8, TimeoutMS: 10000, CleanupMS: 10000, BufferBytes: 1 << 20, Build: Build{ClientSHA256: strings.Repeat("a", 64), ServerSHA256: strings.Repeat("b", 64), Scenario: "txbench-alternate-v1"}, Shards: []Shard{{ID: "a", First: 0, Count: 99}, {ID: "b", First: 99, Count: 1}}}
}
func result(t *testing.T, m Manifest, s Shard, latency time.Duration) ShardResult {
	t.Helper()
	digest, err := m.Digest()
	if err != nil {
		t.Fatal(err)
	}
	up := s.Count * 20 * m.Seconds
	down := s.Count * 50 * m.Seconds
	zero := 0
	return ShardResult{Version: 2, RunID: m.RunID, ManifestSHA256: digest, Shard: s, Build: m.Build, ExitCode: &zero, Status: "passed", Traffic: report.TrafficResult{PlannedUp: up, PlannedDown: down, Ready: int(s.Count), Gates: map[string]int{"ws://a": int(s.Count)}, Load: report.LoadResult{RunID: m.RunID, First: s.First, Sessions: s.Count, PerSession: 20 * m.Seconds, Planned: up, Attempted: up, SendAccepted: up, NetworkStarted: up, ExpectedDown: down, Finalized: true, Terminal: map[report.Outcome]int64{report.Success: up}, InWindow: up}, Latency: samples(up, up, latency), Responses: up, Notifications: down - up, DownInWindow: down}}
}

func samples(sent, completed int64, latency time.Duration) report.LatencyResult {
	h := report.NewLatencies(1)
	for range sent {
		h.Record(0, report.Schedule, latency)
		h.Record(0, report.Send, latency)
	}
	for range completed {
		h.Record(0, report.Response, latency)
		h.Record(0, report.PlannedResponse, latency)
	}
	return h.Snapshot()
}

func TestMergeFullPlanAndHistogram(t *testing.T) {
	m := manifest()
	a := result(t, m, m.Shards[0], time.Millisecond)
	b := result(t, m, m.Shards[1], 100*time.Millisecond)
	s, err := Summarize(m, []ShardResult{a, b})
	if err == nil {
		t.Fatal("慢分片应导致验收失败")
	}
	if s.PlannedUp != 2000 || s.CompletedUp != 2000 || s.Latency.Response.P99US >= 2000 || s.ClientPassed {
		t.Fatalf("unexpected summary %+v", s)
	} // 慢分片不能被总体 P99 掩盖。
	s, err = Summarize(m, []ShardResult{a})
	if err == nil || s.PlannedUp != 2000 || s.UnknownUp != 20 || s.ClientPassed {
		t.Fatalf("missing shard shrank denominator %+v %v", s, err)
	}
}
func TestRejectIdentityAndCorruption(t *testing.T) {
	for _, tc := range []string{"duplicate", "run", "build", "range", "histogram", "counts", "exit", "passed-with-error", "full-plan-short-down", "late-down"} {
		t.Run(tc, func(t *testing.T) {
			m := manifest()
			a := result(t, m, m.Shards[0], time.Millisecond)
			b := result(t, m, m.Shards[1], time.Millisecond)
			rs := []ShardResult{a, b}
			switch tc {
			case "duplicate":
				rs = append(rs, a)
			case "run":
				rs[0].RunID = "other"
			case "build":
				rs[0].Build.ClientSHA256 = strings.Repeat("c", 64)
			case "range":
				rs[0].Shard.First++
			case "histogram":
				rs[0].Traffic.Latency.Histograms[report.Response].Counts = nil
			case "counts":
				rs[0].Traffic.Load.Terminal[report.Success]++
			case "exit":
				rs[0].ExitCode = nil
			case "passed-with-error":
				rs[0].Error = "发生器异常"
			case "full-plan-short-down":
				rs[0].Traffic.Load.ExpectedDown--
				rs[0].Traffic.Notifications--
				rs[0].Traffic.DownInWindow--
			case "late-down":
				rs[0].Traffic.DownInWindow--
				rs[0].Traffic.DownInCleanup = 1
			}
			s, err := Summarize(m, rs)
			if err == nil || s.ClientPassed || s.PlannedUp != 2000 || s.UnknownDown != 4950 || s.CompletedDown != 50 {
				t.Fatalf("accepted %s", tc)
			}
		})
	}
}

func TestAlternatePartialDownEvidence(t *testing.T) {
	m := manifest()
	healthy := result(t, m, m.Shards[0], time.Millisecond)
	// 最后一条 Notify 可在窗口内先到，Pong 跨到收尾期。
	last := result(t, m, m.Shards[1], time.Millisecond)
	last.Traffic.Load.InWindow--
	last.Traffic.Load.InCleanup++
	last.Traffic.DownInWindow--
	last.Traffic.DownInCleanup++
	if _, err := Summarize(m, []ShardResult{healthy, last}); err != nil {
		t.Fatal(err)
	}
	// 20 个计划中缺发 1 个，按缺发探针的奇偶性，实际只可能期望 47 或 48 条下行。
	for _, tc := range []struct {
		down, responses int64
		valid           bool
	}{
		{46, 19, false}, {47, 19, true}, {48, 19, true}, {49, 19, false},
		{48, 18, false}, // 多计一条 Notify 不能抵消缺少的 Pong。
	} {
		b := result(t, m, m.Shards[1], time.Millisecond)
		v := &b.Traffic
		l := &v.Load
		l.NotSent = map[report.NotSentReason]int64{report.Missed: 1}
		l.Attempted, l.NetworkStarted, l.SendAccepted, l.ExpectedDown = 19, 19, 19, tc.down
		l.Terminal[report.Success], l.Terminal[report.Timeout], l.InWindow = tc.responses, 19-tc.responses, tc.responses
		v.Responses, v.Notifications, v.DownInWindow = tc.responses, tc.down-tc.responses, tc.down
		v.Latency = samples(19, tc.responses, time.Millisecond)
		s, err := Summarize(m, []ShardResult{healthy, b})
		if tc.valid {
			if err != nil || !s.ClientPassed || s.LoadSatisfied || s.ExpectedDown != 4950+tc.down || s.DownCompletion != 1 {
				t.Errorf("合法欠发分母未保留 %+v，问题 %v", tc, s.Problems)
			}
		} else if err == nil || s.UnknownDown != 50 || s.CompletedDown != 4950 {
			t.Errorf("异常下行未隔离 %+v，未知 %d，实收 %d", tc, s.UnknownDown, s.CompletedDown)
		}
	}
}

func TestManifestRanges(t *testing.T) {
	for _, kind := range []string{"overlap", "gap", "duplicate"} {
		m := manifest()
		switch kind {
		case "overlap":
			m.Shards[1].First = 98
		case "gap":
			m.Shards[1].First = 100
		case "duplicate":
			m.Shards[1].ID = "a"
		}
		if err := m.Validate(); err == nil {
			t.Fatalf("accepted %s", kind)
		}
	}
}

func TestPartitionEquivalentAndIgnoreReportedPercentile(t *testing.T) {
	m := manifest()
	a := result(t, m, m.Shards[0], time.Millisecond)
	b := result(t, m, m.Shards[1], time.Millisecond)
	a.Traffic.Latency.Response.P99US = 999999
	a.Traffic.UpCompletion = 0
	split, err := Summarize(m, []ShardResult{a, b})
	if err != nil {
		t.Fatal(err)
	}
	m.Shards = []Shard{{ID: "all", Count: 100}}
	single, err := Summarize(m, []ShardResult{result(t, m, m.Shards[0], time.Millisecond)})
	if err != nil {
		t.Fatal(err)
	}
	if !split.ClientPassed || split.CompletedUp != single.CompletedUp || split.Latency.Response != single.Latency.Response {
		t.Fatal("拆分改变结果")
	}
}
func TestCanceledShardRetainsDenominator(t *testing.T) {
	m := manifest()
	a := result(t, m, m.Shards[0], time.Millisecond)
	b := result(t, m, m.Shards[1], time.Millisecond)
	b.Status = "failed"
	code := 1
	b.ExitCode = &code
	b.Traffic.Load.Attempted = 0
	b.Traffic.Load.SendAccepted = 0
	b.Traffic.Load.NetworkStarted = 0
	b.Traffic.Load.ExpectedDown = 0
	b.Traffic.Load.InWindow = 0
	b.Traffic.Load.Terminal = nil
	b.Traffic.Load.NotSent = map[report.NotSentReason]int64{report.Aborted: 20}
	b.Traffic.Responses = 0
	b.Traffic.Notifications = 0
	b.Traffic.DownInWindow = 0
	b.Traffic.Latency = report.NewLatencies(1).Snapshot()
	s, err := Summarize(m, []ShardResult{a, b})
	if err == nil || s.PlannedUp != 2000 || s.CompletedUp != 1980 || s.UnknownUp != 0 || s.NotSent[report.Aborted] != 20 || s.Terminal[report.Success] != 1980 || s.ClientPassed {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestManifestDigestStableAndSensitive(t *testing.T) {
	m := manifest()
	want, err := m.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if want != "55cb4731637825eda28cefb0ccb5b77a81a665ab2729f47f0a32e3d34760ef6e" {
		t.Fatal("未指定目标的 v1 清单摘要改变")
	}
	m.Shards[0], m.Shards[1] = m.Shards[1], m.Shards[0]
	m.Start = m.Start.In(time.FixedZone("local", 8*3600))
	got, err := m.Digest()
	if err != nil || got != want {
		t.Fatal("相同清单的时区或排列改变摘要")
	}
	m.MaxPending++
	got, err = m.Digest()
	if err != nil || got == want {
		t.Fatal("运行参数改变未进入摘要")
	}
}

func TestManifestTargetIdentity(t *testing.T) {
	m := manifest()
	m.Target = "managed"
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	m.Target = "external"
	if m.Validate() == nil {
		t.Fatal("外部集群声明了未经核实的服务端构建")
	}
	m.Build.ServerSHA256 = ""
	a := result(t, m, m.Shards[0], time.Millisecond)
	b := result(t, m, m.Shards[1], time.Millisecond)
	a.Traffic.Gates = map[string]int{"ws://a": 42, "ws://b": 57}
	b.Traffic.Gates = map[string]int{"ws://b": 1}
	s, err := Summarize(m, []ShardResult{a, b})
	if err != nil || !s.ClientPassed || s.Scope != "client-only" || s.Gates["ws://a"] != 42 || s.Gates["ws://b"] != 58 {
		t.Fatalf("未按实际接入地址合并分片 %v %v", s.Gates, err)
	}
	b.Traffic.Gates["ws://b"]++
	s, err = Summarize(m, []ShardResult{a, b})
	if err == nil || s.UnknownUp != 20 || s.Gates["ws://b"] != 57 {
		t.Fatal("Gate 分布与就绪数不符的分片仍计入汇总")
	}
	for _, target := range []string{"", "managed", "other"} {
		m.Target = target
		if m.Validate() == nil {
			t.Fatalf("目标 %q 缺失服务端摘要却校验通过", target)
		}
	}
	m.Target, m.Build.ClientSHA256 = "external", ""
	if m.Validate() == nil {
		t.Fatal("外部模式仍需核对客户端摘要")
	}
}

func TestUnderSupplyDoesNotFailSentRequests(t *testing.T) {
	m := manifest()
	m.Sessions = 1
	m.Shards = []Shard{{ID: "one", Count: 1}}
	m.Seconds = 2
	partial := m
	partial.Seconds = 1
	r := result(t, partial, m.Shards[0], time.Millisecond)
	r.ManifestSHA256, _ = m.Digest()
	r.Traffic.PlannedUp = 40
	r.Traffic.PlannedDown = 100
	r.Traffic.Load.Planned = 40
	r.Traffic.Load.PerSession = 40
	r.Traffic.Load.NotSent = map[report.NotSentReason]int64{report.Missed: 20}
	got, err := Summarize(m, []ShardResult{r})
	if err != nil || !got.ClientPassed || got.LoadSatisfied || got.SupplyRate != .5 || got.UpCompletion != 1 || got.DownCompletion != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	r.Version = 1
	if _, err := Summarize(m, []ShardResult{r}); err == nil {
		t.Fatal("旧结果不能使用新分母")
	}
}

func TestPongOnlyManifestAndMissingShardDenominator(t *testing.T) {
	m := manifest()
	m.DownRate = 20
	m.Build.Scenario = "txbench-pong-v1"
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	r := result(t, m, m.Shards[0], time.Millisecond)
	r.Traffic.PlannedDown = r.Traffic.PlannedUp
	r.Traffic.Load.ExpectedDown = r.Traffic.PlannedUp
	r.Traffic.Notifications = 0
	r.Traffic.DownInWindow = r.Traffic.Responses
	s, err := Summarize(m, []ShardResult{r})
	if err == nil || s.UnknownDown != 20 || s.PlannedDown != 2000 || s.CompletedDown != 1980 {
		t.Fatalf("%+v %v", s, err)
	}

	second := result(t, m, m.Shards[1], time.Millisecond)
	second.Traffic.PlannedDown = second.Traffic.PlannedUp
	second.Traffic.Load.ExpectedDown = second.Traffic.PlannedUp
	second.Traffic.Notifications = 0
	second.Traffic.DownInWindow = second.Traffic.Responses
	complete, err := Summarize(m, []ShardResult{r, second})
	if err != nil || !complete.ClientPassed || complete.CompletedDown != 2000 {
		t.Fatalf("%+v %v", complete, err)
	}
	second.Traffic.Load.ExpectedDown++
	if _, err := Summarize(m, []ShardResult{r, second}); err == nil {
		t.Fatal("20/20实际下行分母不能增加")
	}
	m.Build.Scenario = "txbench-alternate-v1"
	if m.Validate() == nil {
		t.Fatal("错误场景被接受")
	}
}
