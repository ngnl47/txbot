// Package config 定义普通机器人流程和共享接入参数，不包含压测计划。
package config

import (
	"flag"
	"fmt"
	"io"

	"github.com/ngnl47/txbot/modules/player"
)

type Config struct {
	player.Config
	Scenario, PeerCredential string
}

func Parse(args []string) (Config, error) {
	c := Config{}
	f := flag.NewFlagSet("txbot", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	PlayerFlags(f, &c.Config)
	f.StringVar(&c.Scenario, "scenario", "lobby", "有限场景：lobby 或 replay")
	f.StringVar(&c.PeerCredential, "peer-credential", "", "replay 场景中发送离线通知的另一个账号")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if f.NArg() != 0 {
		return c, fmt.Errorf("不接受位置参数")
	}
	if err := ValidatePlayer(c.Config); err != nil {
		return c, err
	}
	if c.Scenario != "lobby" && c.Scenario != "replay" {
		return c, fmt.Errorf("unknown scenario %s", c.Scenario)
	}
	if c.Scenario == "replay" && (c.PeerCredential == "" || c.PeerCredential == c.Credential) {
		return c, fmt.Errorf("replay requires a different peer-credential")
	}
	return c, nil
}
