package touch

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SocketName 小助手在手机网络命名空间里监听的抽象 unix socket（不落文件；App 读不到 /proc/net/unix）。
const SocketName = "@vendor.sensord"

// Serve 接收管家发来的命令，交给 handle：
//
//	tap X Y / swipe X1 Y1 X2 Y2 毫秒（触摸屏，一行一条，做完回 ok）
//	prop hide 名字 / prop set 名字 值（系统属性，见 internal/props）
//	drag X Y（实时拖拽会话）：这一条之后连接不关，持续读 m X Y（移动）/ u X Y（抬起结束），
//	        由 dev 像真手指一样一直按着走（dobox 那样跟手，踩坑 #186）。dev 为 nil 时不支持。
func Serve(dev *Device, handle func(cmd string) error, logf func(string)) error {
	ln, err := net.Listen("unix", SocketName)
	if err != nil {
		return err
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go serveConn(c, dev, handle, logf)
	}
}

func serveConn(c net.Conn, dev *Device, handle func(cmd string) error, logf func(string)) {
	defer c.Close()
	// 只认 root 连进来（管家是宿主机 root，setns 进网络命名空间后还是 uid 0）。
	// 抽象 socket 同一网络命名空间里谁都能连，手机里的 App（uid 10xxx）不能借它点屏幕、改属性。
	if uid, err := peerUID(c); err != nil || uid != 0 {
		logf(fmt.Sprintf("拒绝非 root 连接（uid=%d err=%v）", uid, err))
		return
	}
	br := bufio.NewReader(c)
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	first := strings.TrimSpace(line)
	f := strings.Fields(first)
	if dev != nil && len(f) == 3 && f[0] == "drag" {
		streamDrag(c, br, dev, f, logf)
		return
	}
	if err := handle(first); err != nil {
		logf(err.Error())
		fmt.Fprintf(c, "err %v\n", err)
		return
	}
	fmt.Fprint(c, "ok\n")
}

// peerUID 对端进程的 uid（SO_PEERCRED）。
func peerUID(c net.Conn) (uint32, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, fmt.Errorf("不是 unix 连接")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if cerr != nil {
		return 0, cerr
	}
	return cred.Uid, nil
}

// streamDrag 一次实时拖拽：down 后持续读 m/u 行驱动手指；连接断了就抬手（Abort），绝不卡在按下状态。
func streamDrag(c net.Conn, br *bufio.Reader, dev *Device, f []string, logf func(string)) {
	x, _ := strconv.Atoi(f[1])
	y, _ := strconv.Atoi(f[2])
	g, err := dev.StartDrag(x, y)
	if err != nil {
		fmt.Fprintf(c, "err %v\n", err)
		return
	}
	fmt.Fprint(c, "ok\n") // 已按下
	for {
		_ = c.SetDeadline(time.Now().Add(5 * time.Second)) // 每条消息续命；连接僵了 5 秒内抬手
		line, err := br.ReadString('\n')
		if err != nil {
			_ = g.Abort()
			return
		}
		ff := strings.Fields(strings.TrimSpace(line))
		if len(ff) >= 1 && ff[0] == "u" {
			ex, ey := x, y
			if len(ff) == 3 {
				ex, _ = strconv.Atoi(ff[1])
				ey, _ = strconv.Atoi(ff[2])
			}
			if err := g.End(ex, ey); err != nil {
				logf(err.Error())
			}
			fmt.Fprint(c, "ok\n")
			return
		}
		if len(ff) == 3 && ff[0] == "m" {
			mx, _ := strconv.Atoi(ff[1])
			my, _ := strconv.Atoi(ff[2])
			_ = g.Move(mx, my) // 不逐条回 ok，减少延迟
			x, y = mx, my
		}
	}
}

// Do 执行一条命令。
func (d *Device) Do(cmd string) error {
	f := strings.Fields(cmd)
	n := make([]int, len(f))
	for i := 1; i < len(f); i++ {
		v, err := strconv.Atoi(f[i])
		if err != nil {
			return fmt.Errorf("参数不对：%q", cmd)
		}
		n[i] = v
	}
	switch {
	case len(f) == 3 && f[0] == "tap":
		return d.Tap(n[1], n[2])
	case len(f) == 6 && f[0] == "swipe":
		return d.Swipe(n[1], n[2], n[3], n[4], n[5])
	}
	return fmt.Errorf("不认识的命令：%q", cmd)
}

// Send 管家这边：进手机的网络命名空间（/proc/<容器进程>/ns/net）连小助手，发一条命令，等它做完。
func Send(netnsPath, cmd string, timeout time.Duration) error {
	ch := make(chan error, 1)
	go func() {
		// 网络命名空间按线程算：锁住线程切进去，用完不切回（goroutine 结束时 Go 会丢掉这个线程）
		runtime.LockOSThread()
		fd, err := os.Open(netnsPath)
		if err != nil {
			ch <- err
			return
		}
		defer fd.Close()
		if _, _, e := syscall.RawSyscall(sysSetns, fd.Fd(), syscall.CLONE_NEWNET, 0); e != 0 {
			ch <- fmt.Errorf("进入手机网络命名空间：%v", e)
			return
		}
		c, err := net.DialTimeout("unix", SocketName, 2*time.Second)
		if err != nil {
			ch <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(timeout))
		if _, err := fmt.Fprintf(c, "%s\n", cmd); err != nil {
			ch <- err
			return
		}
		reply, err := bufio.NewReader(c).ReadString('\n')
		if err != nil {
			ch <- err
			return
		}
		if reply = strings.TrimSpace(reply); reply != "ok" {
			ch <- fmt.Errorf("小助手：%s", reply)
			return
		}
		ch <- nil
	}()
	return <-ch
}

// DragConn 管家这边的一次实时拖拽会话：一条连接一直开着（手指不松），把 move/up 实时发给小助手。
// 进网络命名空间要锁线程，所以整条连接的读写都在一个锁死的 goroutine 上跑，外面通过 channel 喂命令。
type DragConn struct {
	cmds   chan string
	closed bool
	mu     sync.Mutex
}

// OpenDrag 进手机网络命名空间连小助手，发 drag X Y 按下手指，建立实时拖拽会话。
func OpenDrag(netnsPath string, x, y int) (*DragConn, error) {
	dc := &DragConn{cmds: make(chan string, 256)}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // 网络命名空间按线程算，锁住不切回（goroutine 结束时 Go 丢掉这个线程）
		fd, err := os.Open(netnsPath)
		if err != nil {
			ready <- err
			return
		}
		defer fd.Close()
		if _, _, e := syscall.RawSyscall(sysSetns, fd.Fd(), syscall.CLONE_NEWNET, 0); e != 0 {
			ready <- fmt.Errorf("进入手机网络命名空间：%v", e)
			return
		}
		c, err := net.DialTimeout("unix", SocketName, 2*time.Second)
		if err != nil {
			ready <- err
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := fmt.Fprintf(c, "drag %d %d\n", x, y); err != nil {
			ready <- err
			return
		}
		reply, err := br.ReadString('\n')
		if err != nil {
			ready <- err
			return
		}
		if strings.TrimSpace(reply) != "ok" {
			ready <- fmt.Errorf("小助手：%s", strings.TrimSpace(reply))
			return
		}
		ready <- nil
		// 持续把命令写给小助手；channel 关了就收工（小助手那边读到 EOF 会自己抬手）
		for cmd := range dc.cmds {
			_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if _, err := fmt.Fprintf(c, "%s\n", cmd); err != nil {
				return
			}
		}
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, _ = br.ReadString('\n') // 等最后一条 u 的 ok（尽力而为）
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return dc, nil
}

// Move 发一条移动（会话满了就丢，避免卡住 HTTP 处理；拖拽丢一两帧无所谓）。
// 要拿 mu、看 closed：End / Abort 关了 channel 之后再发会 panic（send on closed channel）。
func (dc *DragConn) Move(x, y int) {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.closed {
		return
	}
	select {
	case dc.cmds <- fmt.Sprintf("m %d %d", x, y):
	default:
	}
}

// End 发终点并结束会话（抬手）。
func (dc *DragConn) End(x, y int) {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.closed {
		return
	}
	dc.closed = true
	select {
	case dc.cmds <- fmt.Sprintf("u %d %d", x, y):
	case <-time.After(time.Second):
	}
	close(dc.cmds)
}

// Abort 异常收场：直接关会话，小助手读到 EOF 会抬手。
func (dc *DragConn) Abort() {
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.closed {
		return
	}
	dc.closed = true
	close(dc.cmds)
}
