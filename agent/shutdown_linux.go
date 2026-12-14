package main

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
)

// prepareContainerInit 只在 Docker 的 PID 1、exec 安卓前调用。Android init
// 只有在没有 CAP_SYS_BOOT 时才监听容器外部的 SIGTERM，关机末尾会 exit(0)。
// 仅改 Docker 的 stop 超时无法让有重启权限的 init 处理这个信号。
func prepareContainerInit() error {
	if os.Getpid() != 1 {
		return fmt.Errorf("启动器不是 PID 1")
	}
	// bounding set 按线程生效。这个线程接下来直接 exec，不回到 Go 调度器。
	runtime.LockOSThread()
	const capSysBoot = 22 // linux/capability.h
	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, syscall.PR_CAPBSET_DROP, capSysBoot, 0, 0, 0, 0); errno != 0 {
		runtime.UnlockOSThread()
		return fmt.Errorf("去掉 CAP_SYS_BOOT：%w", errno)
	}
	return nil
}
