//go:build !windows

package pnlibs

import (
	"os/signal"
	"syscall"
)

// ignoreNonExitSignals 在 Linux/macOS 等 Unix 平台上忽略 SIGHUP 与 SIGPIPE：
//   - SIGHUP：终端断开或 kill -HUP 时服务照常运行；
//   - SIGPIPE：标准输出/错误接管道且读端提前关闭时，写日志不再触发系统以 141 直接强杀进程而绕过优雅退出。
func ignoreNonExitSignals() {
	signal.Ignore(syscall.SIGHUP, syscall.SIGPIPE)
}
