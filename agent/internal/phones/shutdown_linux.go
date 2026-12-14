package phones

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
)

// Android 第一阶段会重新挂载 /proc，故在真正关机前操作 init 的挂载空间。
// 只绑定 /dev/null，不向 sysrq-trigger 写入任何内容。不会执行镜像内的程序。
func ensureShutdownIsolation(pid int) error {
	if pid <= 1 {
		return fmt.Errorf("无效的容器 PID %d", pid)
	}
	// 看安卓 init 实际使用的 /proc，不能用命令助手所在的旧挂载空间。
	base := filepath.Join("/proc", strconv.Itoa(pid))
	// 先打开目标的命名空间和根目录，切换前拒绝共享宿主机的情况。
	ns, err := os.Open(filepath.Join(base, "ns/mnt"))
	if err != nil {
		return err
	}
	defer ns.Close()
	target, err := ns.Stat()
	if err != nil {
		return err
	}
	self, err := os.Stat("/proc/self/ns/mnt")
	if err != nil {
		return err
	}
	if os.SameFile(target, self) {
		return fmt.Errorf("拒绝修改宿主机挂载")
	}
	path := filepath.Join(base, "root/proc/sysrq-trigger")
	if err := checkSysrqTarget(path); err == nil {
		return nil
	}
	root, err := os.Open(filepath.Join(base, "root"))
	if err != nil {
		return err
	}
	defer root.Close()
	done := make(chan error, 1)
	go func() {
		// unshare 只拆分当前线程的文件系统上下文。该线程随 goroutine 退出销毁。
		runtime.LockOSThread()
		done <- bindShutdownNull(ns, root)
	}()
	if err := <-done; err != nil {
		return err
	}
	return checkSysrqTarget(path)
}

func bindShutdownNull(ns, root *os.File) error {
	var setns uintptr
	switch runtime.GOARCH {
	case "arm64":
		setns = 268
	case "amd64":
		setns = 308
	default:
		return fmt.Errorf("不支持的架构 %s", runtime.GOARCH)
	}
	if err := syscall.Unshare(syscall.CLONE_FS); err != nil {
		return err
	}
	if _, _, e := syscall.RawSyscall(setns, ns.Fd(), syscall.CLONE_NEWNS, 0); e != 0 {
		return e
	}
	if err := syscall.Fchdir(int(root.Fd())); err != nil {
		return err
	}
	if err := syscall.Chroot("."); err != nil {
		return err
	}
	if err := checkSysrqTarget("/dev/null"); err != nil {
		return err
	}
	return syscall.Mount("/dev/null", "/proc/sysrq-trigger", "", syscall.MS_BIND, "")
}

func checkSysrqTarget(path string) error {
	var target syscall.Stat_t
	if err := syscall.Stat(path, &target); err != nil {
		// 没编译 Magic SysRq 的内核没有该接口。
		if os.IsNotExist(err) {
			if _, e := os.Stat("/proc/sysrq-trigger"); os.IsNotExist(e) {
				return nil
			}
		}
		return err
	}
	// Linux /dev/null 是字符设备 1:3。宿主和容器里的设备节点 inode 可不同。
	if target.Mode&syscall.S_IFMT != syscall.S_IFCHR || target.Rdev != 0x103 {
		return fmt.Errorf("sysrq-trigger 没有绑定到 /dev/null")
	}
	return nil
}
