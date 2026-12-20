// Package app 装配进程资源；场景退出前关闭会话，再关闭共享 客户端。
package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/gen/data"
	"github.com/ngnl47/txbot/internal/config"
	"github.com/ngnl47/txbot/internal/report"
	battlecore "github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/scenarios/battle"
	"github.com/ngnl47/txbot/scenarios/lobby"
	"github.com/ngnl47/txbot/scenarios/replay"
)

func Run(ctx context.Context, c config.Config) (result report.Result, err error) {
	start := time.Now()
	result.Status = "failed"
	defer func() {
		result.Duration = time.Since(start)
		if err != nil {
			result.Error = err.Error()
		} else {
			result.Status = "passed"
		}
	}()
	runtime, err := NewRuntime(ctx, c.Config)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, runtime.Close()) }()
	observer := &lobby.Observer{}
	replayObserver := replay.NewObserver()
	consume := func(e session.Event) error {
		if c.Scenario == "replay" {
			if err := replayObserver.Consume(e); err != nil {
				return err
			}
		}
		return observer.Consume(e)
	}
	battleConsume := func(e battlecore.Event) error {
		if v, ok := e.Value.(*cmd.System_Error); ok {
			return fmt.Errorf("battle rejected: %d %s", v.Code, v.Message)
		}
		return nil
	}
	s, steps, err := runtime.Login(ctx, "main", player.LoginOptions{Credential: c.Credential, Consume: consume, BattleConsume: battleConsume})
	result.Steps = append(result.Steps, steps...)
	if err != nil {
		return result, err
	}
	if c.Scenario == "battle" {
		steps, err = battle.Run(ctx, s)
		result.Steps = append(result.Steps, steps...)
		return result, err
	}
	if c.Scenario == "battle-pair" {
		peer, _, e := runtime.Login(ctx, "peer", player.LoginOptions{Credential: c.PeerCredential, BattleConsume: battleConsume})
		if e != nil {
			return result, e
		}
		roleID := s.Role().RoleID
		relogin := func(ctx context.Context) (*player.Client, error) {
			if e := runtime.Release("main"); e != nil {
				return nil, e
			}
			p, _, e := runtime.Login(ctx, "main", player.LoginOptions{Credential: c.Credential, RoleID: roleID, Consume: consume, BattleConsume: battleConsume})
			return p, e
		}
		steps, err = battle.RunPair(ctx, s, peer, relogin, battle.PairOptions{MapID: int32(c.BattleMapID), PeerTeam: data.EnumPvpTeam(c.PeerTeam)})
		result.Steps = append(result.Steps, steps...)
		return result, err
	}
	steps, err = lobby.Run(ctx, s, observer)
	result.Steps = append(result.Steps, steps...)
	if err != nil {
		return result, err
	}
	if c.Scenario == "replay" {
		peer, _, peerErr := runtime.Login(ctx, "peer", player.LoginOptions{Credential: c.PeerCredential})
		if peerErr != nil {
			return result, peerErr
		}
		if peer.Role().RoleID == s.Role().RoleID {
			return result, errors.New("replay requires different roles")
		}
		stepCtx, cancel := context.WithTimeout(ctx, 10*c.Timeout)
		defer cancel()
		steps, err = replay.Run(stepCtx, s, peer, replayObserver)
		result.Steps = append(result.Steps, steps...)
	}
	return result, err
}
