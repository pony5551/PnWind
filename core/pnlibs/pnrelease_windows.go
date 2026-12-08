//go:build windows

package pnlibs

import (
	"os/signal"
	"syscall"
)

// ignoreNonExitSignals 在 Windows 上忽略 SIGHUP（Windows 无 SIGPIPE 信号）。
func ignoreNonExitSignals() {
	signal.Ignore(syscall.SIGHUP)
}
