package bench

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/internal/bench/runfile"
)

func shardConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	m := runfile.Manifest{Target: "managed", Version: 1, RunID: "barrier", AccountPrefix: "debug:barrier", LoginURL: "http://127.0.0.1:1", ServerID: 1001, Start: time.Now().Add(time.Second), Sessions: 4, Seconds: 2, UpRate: 20, DownRate: 50, MaxPending: 8, TimeoutMS: 10000, CleanupMS: 10000, BufferBytes: 1 << 20, Build: runfile.Build{ClientSHA256: strings.Repeat("a", 64), ServerSHA256: strings.Repeat("b", 64), Scenario: "txbench-alternate-v1"}, Shards: []runfile.Shard{{ID: "a", First: 0, Count: 2}, {ID: "b", First: 2, Count: 2}}}
	path := filepath.Join(dir, "manifest.json")
	if err := runfile.WriteJSON(path, m); err != nil {
		t.Fatal(err)
	}
	c, err := Parse([]string{"--evidence-barrier", "--manifest", path, "--shard", "b", "--ready-file", filepath.Join(dir, "ready.json"), "--release-file", filepath.Join(dir, "release.json"), "--result-file", filepath.Join(dir, "result.json")})
	if err != nil {
		t.Fatal(err)
	}
	c.start = m.Start
	return c
}
func TestManifestConfigurationAndRelease(t *testing.T) {
	c := shardConfig(t)
	if c.Shard.First != 2 || c.Connections != 2 || c.Duration != 2*time.Second || c.Credential != "debug:barrier" {
		t.Fatalf("%+v", c)
	}
	digest, _ := c.Manifest.Digest()
	if err := runfile.WriteJSON(c.ReleaseFile, Release{c.Manifest.RunID, digest}); err != nil {
		t.Fatal(err)
	}
	if err := waitRelease(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	var ready Ready
	if err := runfile.ReadJSON(c.ReadyFile, &ready); err != nil || ready.ShardID != "b" || ready.ManifestSHA256 != digest {
		t.Fatalf("%+v %v", ready, err)
	}
	if err := runfile.WriteJSON(c.ReleaseFile, Release{"wrong", digest}); err != nil {
		t.Fatal(err)
	}
	if err := waitRelease(context.Background(), c); err == nil {
		t.Fatal("接受其他运行放行")
	}
}
func TestBarrierCancellationAndLateRelease(t *testing.T) {
	c := shardConfig(t)
	digest, _ := c.Manifest.Digest()
	if err := runfile.WriteJSON(c.ReleaseFile, Release{c.Manifest.RunID, digest}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitRelease(ctx, c); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.start = time.Now().Add(-time.Second)
	if err := waitRelease(context.Background(), c); err == nil {
		t.Fatal("不能顺延已开始窗口")
	}
}
func TestCanceledShardKeepsFullDenominator(t *testing.T) {
	c := shardConfig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Run(ctx, c)
	if err == nil || r.Status != "failed" || r.Traffic.Load.First != 2 || r.Traffic.Load.Planned != 80 || r.Traffic.Load.NotSent[report.Aborted] != 80 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestManifestRejectsOverridesAndArtifactCollision(t *testing.T) {
	c := shardConfig(t)
	args := []string{"--evidence-barrier", "--manifest", filepath.Join(filepath.Dir(c.ReadyFile), "manifest.json"), "--shard", "b", "--ready-file", c.ReadyFile, "--release-file", c.ReleaseFile, "--result-file", c.ResultFile}
	if _, err := Parse(append(append([]string(nil), args...), "--duration", "1s")); err == nil {
		t.Fatal("不能覆盖清单窗口")
	}
	if _, err := Parse(append(append([]string(nil), args...), "--result-file", c.ReadyFile)); err == nil {
		t.Fatal("结果不能覆盖就绪文件")
	}
}

func TestManifestTargetControlsEvidenceBarrier(t *testing.T) {
	c := shardConfig(t)
	path := filepath.Join(filepath.Dir(c.ReadyFile), "manifest.json")
	args := []string{"--manifest", path, "--shard", "b", "--ready-file", c.ReadyFile, "--release-file", c.ReleaseFile, "--result-file", c.ResultFile}
	c.Manifest.Target = ""
	if err := runfile.WriteJSON(path, c.Manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(args); err == nil {
		t.Fatal("只有离线汇总可以读取省略目标的原构建清单")
	}
	c.Manifest.Target = "managed"
	if err := runfile.WriteJSON(path, c.Manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(args); err == nil {
		t.Fatal("托管模式缺少服务端取证屏障")
	}
	if _, err := Parse(append(args, "--evidence-barrier")); err != nil {
		t.Fatal(err)
	}
	c.Manifest.Target = "external"
	c.Manifest.Build.ServerSHA256 = ""
	if err := runfile.WriteJSON(path, c.Manifest); err != nil {
		t.Fatal(err)
	}
	got, err := Parse(args)
	if err != nil || got.LoginURL != c.LoginURL || got.Manifest.Build.ServerSHA256 != "" || got.EvidenceBarrier {
		t.Fatalf("外部接入异常 %+v %v", got, err)
	}
	if _, err := Parse(append(args, "--evidence-barrier")); err == nil {
		t.Fatal("外部模式不能等待托管集群的关闭许可")
	}
}

func TestEvidenceBarrierIdentityAndCancellation(t *testing.T) {
	c := shardConfig(t)
	c.EvidenceBarrier = true
	digest, _ := c.Manifest.Digest()
	release := c.ResultFile + ".close.json"
	if err := runfile.WriteJSON(release, Release{"wrong", digest}); err != nil {
		t.Fatal(err)
	}
	if err := waitEvidence(context.Background(), c, Evidence{}); err == nil {
		t.Fatal("接受错误关闭许可")
	}
	if err := runfile.WriteJSON(release, Release{c.Manifest.RunID, digest}); err != nil {
		t.Fatal(err)
	}
	if err := waitEvidence(context.Background(), c, Evidence{Sent: 2, Completed: 2, ReceivedByGate: map[string]int64{"ws://a": 3, "ws://b": 2}}); err != nil {
		t.Fatal(err)
	}
	var got Evidence
	if err := runfile.ReadJSON(c.ResultFile+".settled.json", &got); err != nil || got.RunID != c.Manifest.RunID || got.ShardID != c.Shard.ID || got.Sent != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if got.ReceivedByGate["ws://a"] != 3 || got.ReceivedByGate["ws://b"] != 2 {
		t.Fatal("缺少逐 Gate 实收证据")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitEvidence(ctx, c, Evidence{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestEvidenceBarrierMissingPermitHasFiniteDeadline(t *testing.T) {
	c := shardConfig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := waitEvidence(ctx, c, Evidence{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := Parse([]string{"--evidence-barrier"}); err == nil {
		t.Fatal("无清单不能等待外部取证")
	}
}
