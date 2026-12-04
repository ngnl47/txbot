package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/ngnl47/txbot/internal/app"
	"github.com/ngnl47/txbot/internal/config"
	"github.com/ngnl47/txbot/internal/control"
	"golang.org/x/sys/unix"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "txbot:", err)
		os.Exit(1)
	}
}
func run() error {
	cfg, err := config.Parse(os.Args[1:])
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if cfg.RunMode == "stdio" {
		// 保留原 stdout 管道为协议出口；已被依赖持有的 fd 1 也统一转向 stderr。
		input, closeInput, err := controlFile(os.Stdin)
		if err != nil {
			return err
		}
		defer closeInput()
		output, closeOutput, err := controlFile(os.Stdout)
		if err != nil {
			return err
		}
		defer closeOutput()
		if err = unix.Dup2(int(os.Stderr.Fd()), int(os.Stdout.Fd())); err != nil {
			return err
		}
		return control.Run(ctx, cfg.Config, input, output)
	}
	result, runErr := app.Run(ctx, cfg)
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return err
	}
	return runErr
}
