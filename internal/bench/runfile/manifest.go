// Package runfile 定义压测运行文件与离线汇总，不管理连接或启动远端进程。
package runfile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

type Build struct{ ClientSHA256, ServerSHA256, Scenario string }
type Shard struct {
	ID           string
	First, Count int64
}

// Manifest 是完整计划的唯一分母来源。支持 20/50、20/20，保留原验收阈值。
type Manifest struct {
	// 省略 Target 的既有 v1 清单仍需核对服务端摘要，并保持原清单摘要。
	Target                                        string `json:",omitempty"`
	LoginURL                                      string
	ServerID                                      int64
	Version                                       int
	RunID, AccountPrefix                          string
	Start                                         time.Time
	Sessions, Seconds, UpRate, DownRate           int64
	MaxPending, TimeoutMS, CleanupMS, BufferBytes int64
	Build                                         Build
	Shards                                        []Shard
}

func (m Manifest) Validate() error {
	if m.LoginURL == "" || m.ServerID <= 0 || m.Version != 1 || m.RunID == "" || m.AccountPrefix == "" || m.Start.IsZero() || m.Sessions <= 0 || m.Seconds <= 0 || m.Seconds > 1000000 || m.Sessions > math.MaxInt64/(50*m.Seconds) || m.UpRate != 20 || (m.DownRate != 50 && m.DownRate != 20) || m.MaxPending <= 0 || m.TimeoutMS != 10000 || m.CleanupMS != 10000 || m.BufferBytes <= 0 || (m.DownRate == 50 && m.Build.Scenario != "txbench-alternate-v1" || m.DownRate == 20 && m.Build.Scenario != "txbench-pong-v1") {
		return fmt.Errorf("运行清单版本、身份或负载契约无效")
	}
	digests := []string{m.Build.ClientSHA256}
	switch m.Target {
	case "", "managed":
		digests = append(digests, m.Build.ServerSHA256)
	case "external":
		if m.Build.ServerSHA256 != "" {
			return fmt.Errorf("外部集群不声明服务端构建摘要")
		}
	default:
		return fmt.Errorf("未知目标模式 %q", m.Target)
	}
	for _, s := range digests {
		v, e := hex.DecodeString(s)
		if e != nil || len(v) != sha256.Size {
			return fmt.Errorf("包摘要必须为 SHA256")
		}
	}
	shards := append([]Shard(nil), m.Shards...)
	sort.Slice(shards, func(i, j int) bool { return shards[i].First < shards[j].First })
	ids := map[string]bool{}
	next := int64(0)
	for _, s := range shards {
		if s.ID == "" || ids[s.ID] || s.First != next || s.Count <= 0 || s.Count > m.Sessions-next {
			return fmt.Errorf("分片重叠、遗漏或身份重复")
		}
		ids[s.ID] = true
		next += s.Count
	}
	if next != m.Sessions {
		return fmt.Errorf("分片未覆盖全部会话")
	}
	return nil
}

// Digest 规范化时间与分片顺序，使相同计划不受 JSON 排版影响。
func (m Manifest) Digest() (string, error) {
	if err := m.Validate(); err != nil {
		return "", err
	}
	m.Start = m.Start.UTC()
	m.Shards = append([]Shard(nil), m.Shards...)
	sort.Slice(m.Shards, func(i, j int) bool { return m.Shards[i].First < m.Shards[j].First })
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
