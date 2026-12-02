package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/ngnl47/txbot/internal/bench/runfile"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/ngnl47/txbot/internal/bench"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "txbench:", err)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) > 1 && os.Args[1] == "summarize" {
		return summarize(os.Args[2:])
	}
	if len(os.Args) < 2 || os.Args[1] != "run" {
		return fmt.Errorf("用法：txbench run [参数] 或 txbench summarize --manifest 清单 结果文件...")
	}
	cfg, err := bench.Parse(os.Args[2:])
	if err != nil {
		return err
	}
	if cfg.Manifest != nil {
		for _, path := range []string{cfg.ReadyFile, cfg.ReleaseFile, cfg.ResultFile} {
			if _, e := os.Stat(path); e == nil {
				return fmt.Errorf("运行文件已存在：%s", path)
			} else if !errors.Is(e, os.ErrNotExist) {
				return e
			}
		}
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		hash, e := runfile.FileSHA256(exe)
		if e != nil {
			return e
		}
		if hash != cfg.Manifest.Build.ClientSHA256 {
			return fmt.Errorf("实际客户端包摘要与清单不符")
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	result, runErr := bench.Run(ctx, cfg)
	if cfg.Manifest != nil {
		digest, e := cfg.Manifest.Digest()
		if e != nil {
			return e
		}
		code := 0
		if runErr != nil {
			code = 1
		}
		shard := runfile.ShardResult{Version: 2, RunID: cfg.Manifest.RunID, ManifestSHA256: digest, Shard: cfg.Shard, Build: cfg.Manifest.Build, ExitCode: &code, Status: result.Status, Error: result.Error, Traffic: *result.Traffic}
		if e = runfile.WriteJSON(cfg.ResultFile, shard); e != nil {
			return errors.Join(runErr, e)
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return err
	}
	return runErr
}

// summarize 仅处理本地结果文件，不启动连接或推断缺失分片已完成。
func summarize(args []string) error {
	f := flag.NewFlagSet("txbench summarize", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	path := f.String("manifest", "", "完整运行清单")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return fmt.Errorf("需要 --manifest")
	}
	var m runfile.Manifest
	if err := runfile.ReadJSON(*path, &m); err != nil {
		return err
	}
	var results []runfile.ShardResult
	var readErrors []string
	for _, path := range f.Args() {
		var r runfile.ShardResult
		if err := runfile.ReadJSON(path, &r); err != nil {
			readErrors = append(readErrors, err.Error())
			continue
		}
		results = append(results, r)
	}
	summary, err := runfile.Summarize(m, results)
	if len(readErrors) > 0 {
		summary.Problems = append(summary.Problems, readErrors...)
		summary.ClientPassed = false
		err = fmt.Errorf("存在不可读取的分片结果")
	}
	if writeErr := json.NewEncoder(os.Stdout).Encode(summary); writeErr != nil {
		return writeErr
	}
	return err
}
