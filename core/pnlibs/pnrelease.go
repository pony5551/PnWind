package pnlibs

import (
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
)

// 程序开始退出
var processQuitReady int32 = 0

func SetProcessQuitReady(value bool) {
	var intVal int32
	if value {
		intVal = 1
	}
	atomic.StoreInt32(&processQuitReady, intVal)
}

func GetProcessQuitReady() bool {
	return atomic.LoadInt32(&processQuitReady) != 0
}

// ExitWatch 监听退出信号与运行期异常退出触发通道 trigger：
// 从调用这一刻起登记退出信号（SIGINT、SIGTERM、SIGQUIT），并同时监听运行期异常退出触发通道 trigger
// （如 core.Boot 中 app.Listener(ln) 在 ln.Ready() 之后意外返回错误）。
// 调用之前（服务还在启动）收到退出信号，按系统默认处理：进程立刻结束。
// 契约说明：
//   - 当 trigger 为 nil 时仅监听 OS 退出信号；
//   - 无论因 OS 信号还是 trigger 触发退出，均严格按 fns 原定顺序无超时等待每一步关闭函数执行完（守住优雅退出绝对等待红线）；
//   - 若由 trigger 率先触发，返回该触发错误（若通道值为 nil 则返回非 nil 兜底错误），供调用方以非零状态退出避免僵尸进程；由 OS 信号触发则返回 nil。
func ExitWatch(ExitName string, trigger <-chan error, fns ...func() error) error {
	// 忽略不应触发进程直接终止的信号（Unix 上为 SIGHUP 与 SIGPIPE，Windows 上为 SIGHUP）
	ignoreNonExitSignals()
	// 程序无法捕获信号 SIGKILL 和 SIGSTOP （终止和暂停进程），因此 os/signal 包对这两个信号无效。
	quitChannel := make(chan os.Signal, 1)
	signal.Notify(quitChannel, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer signal.Stop(quitChannel)

	// 阻塞等待退出信号或运行期监听异常触发
	var triggerErr error
	select {
	case s := <-quitChannel:
		SetProcessQuitReady(true)
		log.Printf("%s:接收到信号[%s]执行关闭函数", ExitName, s.String())
	case err := <-trigger:
		SetProcessQuitReady(true)
		if err != nil {
			triggerErr = err
		} else {
			triggerErr = os.ErrClosed
		}
		log.Errorf("%s:运行期主监听意外退出(%v)，开始执行优雅关闭流程", ExitName, triggerErr)
	}

	// 等待期间再来的信号只记日志，不打断等待。
	// 这里原来是 close(quitChannel)：通道关了却还在接收信号，第二个信号一到就 panic，关闭函数跑不完。
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		for {
			select {
			case s := <-quitChannel:
				log.Warnf("%s:已在退出中，正在等待关闭函数执行完，忽略重复的退出信号[%s]", ExitName, s.String())
			case <-finished:
				return
			}
		}
	}()

	for i := range fns {
		if fns[i] == nil {
			continue
		}
		if err := fns[i](); err != nil {
			log.Println("Watch:", err)
		}
	}
	log.Printf("%s:关闭函数执行完成", ExitName)
	return triggerErr
}
