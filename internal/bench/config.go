package bench

import (
	"flag"
	"fmt"
	"github.com/ngnl47/txbot/internal/bench/runfile"
	"io"
	"path/filepath"
	"time"

	"github.com/ngnl47/txbot/internal/config"
	"github.com/ngnl47/txbot/modules/player"
)

// Config 仅供压测进程使用；接入参数复用普通客户端契约。
type Config struct {
	EvidenceBarrier                    bool
	Manifest                           *runfile.Manifest
	Shard                              runfile.Shard
	ReadyFile, ReleaseFile, ResultFile string
	start                              time.Time
	player.Config
	DownRate               int64
	Connections            int
	Duration, RampInterval time.Duration
}

func Parse(args []string) (Config, error) {
	c := Config{}
	f := flag.NewFlagSet("txbench run", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	config.PlayerFlags(f, &c.Config)
	f.BoolVar(&c.EvidenceBarrier, "evidence-barrier", false, "结算后保持连接，等待服务端取证许可关闭")
	manifest := f.String("manifest", "", "运行清单文件")
	shard := f.String("shard", "", "本进程分片 ID")
	f.StringVar(&c.ReadyFile, "ready-file", "", "本分片就绪文件")
	f.StringVar(&c.ReleaseFile, "release-file", "", "全分片统一放行文件")
	f.StringVar(&c.ResultFile, "result-file", "", "本分片结果文件")
	f.Int64Var(&c.DownRate, "down-rate", 50, "每会话每秒下行数：20或50")
	f.IntVar(&c.Connections, "connections", 4, "会话数")
	f.DurationVar(&c.Duration, "duration", 2*time.Second, "正式窗口，整秒")
	f.DurationVar(&c.RampInterval, "ramp-interval", 25*time.Millisecond, "逐会话接入间隔")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if f.NArg() != 0 {
		return c, fmt.Errorf("不接受位置参数")
	}
	if c.EvidenceBarrier && *manifest == "" {
		return c, fmt.Errorf("取证屏障需要运行清单")
	}
	if *manifest != "" {
		var m runfile.Manifest
		if err := runfile.ReadJSON(*manifest, &m); err != nil {
			return c, err
		}
		if err := m.Validate(); err != nil {
			return c, err
		}
		if m.Target == "" {
			return c, fmt.Errorf("运行清单必须明确指定 managed 或 external")
		}
		if c.EvidenceBarrier != (m.Target == "managed") {
			return c, fmt.Errorf("托管集群必须启用 --evidence-barrier，外部集群不得启用")
		}
		conflict := ""
		f.Visit(func(v *flag.Flag) {
			switch v.Name {
			case "down-rate", "login", "server", "credential", "connections", "duration", "timeout", "max-pending", "buffer-bytes":
				conflict = v.Name
			}
		})
		if conflict != "" {
			return c, fmt.Errorf("清单模式不允许覆盖 --%s", conflict)
		}
		found := false
		for _, s := range m.Shards {
			if s.ID == *shard {
				c.Shard = s
				found = true
			}
		}
		if !found || c.ReadyFile == "" || c.ReleaseFile == "" || c.ResultFile == "" {
			return c, fmt.Errorf("清单模式需要有效 shard 及 ready/release/result 文件")
		}
		paths := map[string]bool{}
		for _, path := range []string{*manifest, c.ReadyFile, c.ReleaseFile, c.ResultFile} {
			absolute, err := filepath.Abs(path)
			if err != nil {
				return c, err
			}
			if paths[absolute] {
				return c, fmt.Errorf("清单、就绪、放行和结果文件必须不同")
			}
			paths[absolute] = true
		}
		c.DownRate = m.DownRate
		c.Manifest = &m
		c.LoginURL = m.LoginURL
		c.ServerID = m.ServerID
		c.Credential = m.AccountPrefix
		c.Connections = int(c.Shard.Count)
		c.Duration = time.Duration(m.Seconds) * time.Second
		c.Timeout = time.Duration(m.TimeoutMS) * time.Millisecond
		c.MaxPending = int(m.MaxPending)
		c.BufferBytes = int(m.BufferBytes)
	} else if *shard != "" || c.ReadyFile != "" || c.ReleaseFile != "" || c.ResultFile != "" {
		return c, fmt.Errorf("分片文件参数必须与 manifest 一起使用")
	}
	if err := config.ValidatePlayer(c.Config); err != nil {
		return c, err
	}
	if (c.DownRate != 20 && c.DownRate != 50) || c.Connections <= 0 || c.Duration <= 0 || c.Duration%time.Second != 0 || c.Duration/time.Second > 1000000 || c.RampInterval < 0 {
		return c, fmt.Errorf("无效 traffic 计划")
	}
	return c, nil
}
