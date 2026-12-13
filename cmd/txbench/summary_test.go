package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/internal/bench/runfile"
)

func TestSummarizeMissingShardOutputsFullPlan(t *testing.T) {
	dir := t.TempDir()
	m := runfile.Manifest{LoginURL: "http://127.0.0.1:9102", ServerID: 1001, Version: 1, RunID: "cli", AccountPrefix: "cli", Start: time.Now(), Sessions: 4, Seconds: 2, UpRate: 20, DownRate: 50, MaxPending: 8, TimeoutMS: 10000, CleanupMS: 10000, BufferBytes: 1 << 20, Build: runfile.Build{ClientSHA256: strings.Repeat("a", 64), ServerSHA256: strings.Repeat("b", 64), Scenario: "txbench-alternate-v1"}, Shards: []runfile.Shard{{ID: "a", Count: 4}}}
	b, _ := json.Marshal(m)
	path := filepath.Join(dir, "run.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := summarizeForTest(t, []string{"--manifest", path})
	if err == nil {
		t.Fatal("缺少结果应失败")
	}
	if s.ClientPassed || s.PlannedUp != 160 || s.PlannedDown != 400 || s.UnknownUp != 160 {
		t.Fatalf("%+v", s)
	}
}

func TestSummarizeKeepsHealthyShardAfterMalformedFile(t *testing.T) {
	dir := t.TempDir()
	m := runfile.Manifest{LoginURL: "http://127.0.0.1:9102", ServerID: 1001, Version: 1, RunID: "mixed", AccountPrefix: "test", Start: time.Now(), Sessions: 2, Seconds: 1, UpRate: 20, DownRate: 50, MaxPending: 8, TimeoutMS: 10000, CleanupMS: 10000, BufferBytes: 1 << 20, Build: runfile.Build{ClientSHA256: strings.Repeat("a", 64), ServerSHA256: strings.Repeat("b", 64), Scenario: "txbench-alternate-v1"}, Shards: []runfile.Shard{{ID: "bad", Count: 1}, {ID: "healthy", First: 1, Count: 1}}}
	digest, err := m.Digest()
	if err != nil {
		t.Fatal(err)
	}
	latencies := report.NewLatencies(1)
	for i := 0; i < 20; i++ {
		for _, kind := range []int{report.Response, report.PlannedResponse, report.Send, report.Schedule} {
			latencies.Record(0, kind, time.Millisecond)
		}
	}
	zero := 0
	healthy := runfile.ShardResult{
		Version: 2, RunID: m.RunID, ManifestSHA256: digest, Shard: m.Shards[1], Build: m.Build, ExitCode: &zero, Status: "passed",
		Traffic: report.TrafficResult{
			PlannedUp: 20, PlannedDown: 50, Ready: 1, Gates: map[string]int{"ws://a": 1},
			Load:    report.LoadResult{RunID: m.RunID, First: 1, Sessions: 1, PerSession: 20, Planned: 20, Attempted: 20, SendAccepted: 20, NetworkStarted: 20, ExpectedDown: 50, Finalized: true, Terminal: map[report.Outcome]int64{report.Success: 20}, InWindow: 20},
			Latency: latencies.Snapshot(), Responses: 20, Notifications: 30, DownInWindow: 50,
		},
	}
	for name, value := range map[string]any{"manifest.json": m, "healthy.json": healthy} {
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	badPath := filepath.Join(dir, "bad.json")
	const malformed = `{"Version":`
	if err := os.WriteFile(badPath, []byte(malformed), 0600); err != nil {
		t.Fatal(err)
	}
	// 损坏文件在前，后续健康结果仍应计入；整轮失败不能缩小计划分母。
	s, err := summarizeForTest(t, []string{"--manifest", filepath.Join(dir, "manifest.json"), badPath, filepath.Join(dir, "healthy.json")})
	if err == nil || s.ClientPassed || s.LoadSatisfied || s.PlannedUp != 40 || s.PlannedDown != 100 || s.UnknownUp != 20 || s.UnknownDown != 50 || s.CompletedUp != 20 || s.CompletedDown != 50 {
		t.Fatalf("损坏文件导致丢失健康结果或改变分母：%+v, %v", s, err)
	}
	if len(s.Shards) != 2 || s.Shards[0].Status != "unknown" || s.Shards[1].Status != "passed" || s.Shards[1].Success != 20 || s.Shards[1].Down != 50 || s.Latency.Response.Count != 20 {
		t.Fatalf("分片身份、状态或延迟证据丢失：%+v", s)
	}
	if !strings.Contains(strings.Join(s.Problems, "\n"), "unexpected EOF") {
		t.Fatalf("未保留解析错误：%v", s.Problems)
	}
	if b, err := os.ReadFile(badPath); err != nil || string(b) != malformed {
		t.Fatalf("原始失败证据被改写：%q, %v", b, err)
	}
}

func summarizeForTest(t *testing.T, args []string) (runfile.Summary, error) {
	t.Helper()
	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, "out.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	old := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = old }()
	runErr := summarize(args)
	if _, err = out.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var s runfile.Summary
	if err = json.NewDecoder(out).Decode(&s); err != nil {
		t.Fatal(err)
	}
	return s, runErr
}
