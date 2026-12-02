// Package app 装配进程资源；场景退出前关闭会话，再关闭共享 Due Client。
package app

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ngnl47/txbot/internal/config"
	"github.com/ngnl47/txbot/internal/report"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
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
	httpClient := &http.Client{Timeout: c.Timeout}
	defer httpClient.CloseIdleConnections()
	network := transport.New(ctx, c.BufferBytes, c.Timeout)
	defer network.Close()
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
	s, url, steps, err := player.Login(ctx, httpClient, network, c.Config, c.Credential, consume)
	if s != nil {
		defer func() { err = errors.Join(err, s.Close()) }()
	}
	result.Steps = append(result.Steps, steps...)
	if err != nil {
		return result, err
	}
	steps, err = lobby.Run(ctx, s, s.Role().RoleID, observer)
	result.Steps = append(result.Steps, steps...)
	if err != nil {
		return result, err
	}
	if c.Scenario == "replay" {
		peer, _, _, peerErr := player.Login(ctx, httpClient, network, c.Config, c.PeerCredential, nil)
		if peer != nil {
			defer func() { err = errors.Join(err, peer.Close()) }()
		}
		if peerErr != nil {
			return result, peerErr
		}
		if peer.Role().RoleID == s.Role().RoleID {
			return result, errors.New("replay requires different roles")
		}
		stepCtx, cancel := context.WithTimeout(ctx, 10*c.Timeout)
		defer cancel()
		steps, err = replay.Run(stepCtx, s, peer, network, url, replayObserver)
		result.Steps = append(result.Steps, steps...)
	}
	return result, err
}
