package bench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ngnl47/txbot/internal/bench/runfile"
)

// Ready 只证明本分片接入与预热完成，不表示其他分片已就绪。
type Ready struct {
	RunID, ManifestSHA256, ShardID string
	At                             time.Time
	Sessions                       int
}
type Release struct{ RunID, ManifestSHA256 string }

func waitRelease(ctx context.Context, c Config) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	digest, err := c.Manifest.Digest()
	if err != nil {
		return err
	}
	if !time.Now().Before(c.start) {
		return fmt.Errorf("准备完成时统一窗口已经开始")
	}
	if err = runfile.WriteJSON(c.ReadyFile, Ready{c.Manifest.RunID, digest, c.Shard.ID, time.Now().UTC(), c.Connections}); err != nil {
		return err
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(time.Until(c.start))
	defer deadline.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var release Release
		err = runfile.ReadJSON(c.ReleaseFile, &release)
		if err == nil {
			if release.RunID != c.Manifest.RunID || release.ManifestSHA256 != digest {
				return fmt.Errorf("放行文件不属于本轮清单")
			}
			if !time.Now().Before(c.start) {
				return fmt.Errorf("收到放行时窗口已开始")
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("窗口前未收到全分片放行")
		case <-ticker.C:
		}
	}
}

// Evidence 在最后 Ack 本地提交后记录结算量；不把提交当作服务端已经裁剪。
type Evidence struct {
	AckSubmitted                                                  bool
	RunID, ManifestSHA256, ShardID                                string
	Sent, Completed, ExpectedDown, ReceivedDown, Invalid, Pending int64
	ReceivedByGate                                                map[string]int64
}

func waitEvidence(ctx context.Context, c Config, row Evidence) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	digest, err := c.Manifest.Digest()
	if err != nil {
		return err
	}
	row.RunID, row.ManifestSHA256, row.ShardID = c.Manifest.RunID, digest, c.Shard.ID
	if err = runfile.WriteJSON(c.ResultFile+".settled.json", row); err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, c.start.Add(c.Duration+60*time.Second))
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var permit Release
		err := runfile.ReadJSON(c.ResultFile+".close.json", &permit)
		if err == nil {
			if permit.RunID != row.RunID || permit.ManifestSHA256 != digest {
				return fmt.Errorf("关闭许可不属于本轮清单")
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
