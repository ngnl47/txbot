package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// controlFile 将继承的 Unix 管道接入 Go poller，使 Close 能唤醒阻塞的读写。
// 保留一个描述符用于恢复共享文件状态，避免人工终端退出后留下 O_NONBLOCK。
func controlFile(source *os.File) (*os.File, func(), error) {
	fd, err := unix.Dup(int(source.Fd()))
	if err != nil {
		return nil, nil, err
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	restore, err := unix.Dup(fd)
	if err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	if err = unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		unix.Close(restore)
		return nil, nil, err
	}
	file := os.NewFile(uintptr(fd), "txbot-control")
	cleanup := func() { file.Close(); _, _ = unix.FcntlInt(uintptr(restore), unix.F_SETFL, flags); unix.Close(restore) }
	return file, cleanup, nil
}
