// Package config 定义普通机器人流程和共享接入参数，不包含压测计划。
package config

import (
	"flag"
	"fmt"
	"io"

	"github.com/ngnl47/txbot/gen/data"
	"github.com/ngnl47/txbot/modules/player"
)

type Config struct {
	player.Config
	RunMode, Scenario, PeerCredential string
	BattleMapID, PeerTeam             int
}

func Parse(args []string) (Config, error) {
	c := Config{}
	var battleFile string
	f := flag.NewFlagSet("txbot", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	PlayerFlags(f, &c.Config)
	f.StringVar(&battleFile, "battle-config", "", "战斗可信公钥 YAML")
	f.StringVar(&c.RunMode, "run-mode", "scenario", "运行模式：scenario 或 stdio")
	f.StringVar(&c.Scenario, "scenario", "lobby", "有限场景：lobby、replay、battle 或 battle-pair")
	f.StringVar(&c.PeerCredential, "peer-credential", "", "replay/battle-pair 的另一个账号")
	f.IntVar(&c.BattleMapID, "battle-map", 1001, "battle-pair 地图配置 ID")
	f.IntVar(&c.PeerTeam, "peer-team", int(data.EnumPvpTeam_Blue), "battle-pair 加入方阵营：1 红，2 蓝")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if battleFile != "" {
		key, err := loadBattleKey(battleFile)
		if err != nil {
			return c, err
		}
		c.BattlePublicKey = key
	}
	if f.NArg() != 0 {
		return c, fmt.Errorf("不接受位置参数")
	}
	if c.RunMode != "scenario" && c.RunMode != "stdio" {
		return c, fmt.Errorf("unknown mode %s", c.RunMode)
	}
	if c.RunMode == "stdio" {
		invalid := false
		f.Visit(func(v *flag.Flag) {
			if v.Name == "credential" || v.Name == "scenario" || v.Name == "peer-credential" || v.Name == "battle-map" || v.Name == "peer-team" {
				invalid = true
			}
		})
		if invalid {
			return c, fmt.Errorf("stdio 模式通过指令登录，不接受场景或账号参数")
		}
		if err := validateConnection(c.Config); err != nil {
			return c, err
		}
		return c, nil
	}
	if err := ValidatePlayer(c.Config); err != nil {
		return c, err
	}
	if c.Scenario != "lobby" && c.Scenario != "replay" && c.Scenario != "battle" && c.Scenario != "battle-pair" {
		return c, fmt.Errorf("unknown scenario %s", c.Scenario)
	}
	if (c.Scenario == "battle" || c.Scenario == "battle-pair") && c.BattlePublicKey == "" {
		return c, fmt.Errorf("battle 场景需要 battle-config")
	}
	if (c.Scenario == "replay" || c.Scenario == "battle-pair") && (c.PeerCredential == "" || c.PeerCredential == c.Credential) {
		return c, fmt.Errorf("场景需要不同的 peer-credential")
	}
	if c.Scenario == "battle-pair" && (c.BattleMapID <= 0 || c.BattleMapID > 2147483647 || (c.PeerTeam != int(data.EnumPvpTeam_Red) && c.PeerTeam != int(data.EnumPvpTeam_Blue))) {
		return c, fmt.Errorf("battle-pair 需要有效地图 ID 和红/蓝阵营")
	}
	return c, nil
}
