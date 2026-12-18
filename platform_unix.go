//go:build darwin || linux

package main

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

const (
	lockExclusive    = syscall.LOCK_EX
	lockShared       = syscall.LOCK_SH
	lockTryExclusive = syscall.LOCK_EX | syscall.LOCK_NB
	errLockBusy      = syscall.EWOULDBLOCK
)

func openInput(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

func privateDirectory(_ string, info os.FileInfo) bool {
	return info.Mode().Perm()&0077 == 0 && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid())
}

func safeWorkDir(_ string, info os.FileInfo) bool { return info.Mode().Perm()&0002 == 0 }

func lockFile(path string, mode int) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), mode); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func configureReaper(cmd *exec.Cmd, watch *os.File) {
	cmd.ExtraFiles = []*os.File{watch}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func claimWatch(context.Context, string, string) (func(), error) {
	// The parent passed its flock on descriptor 3. Don't share it with Docker.
	syscall.CloseOnExec(3)
	return func() { syscall.Close(3) }, nil
}
