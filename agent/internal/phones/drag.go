package phones

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/touch"
)

// 实时拖拽（dobox 那样鼠标跟手，踩坑 #186）：右键按下在手机里按下一个真手指，鼠标移动实时跟手，
// 松开抬手。靠一条一直开着的连接发给手机里的小助手（见 internal/touch 的 DragConn / streamDrag）。
// 每台手机同时最多一个拖拽会话；连接僵了或超时自动抬手，绝不把触摸屏卡在按下状态。

const dragSessionTTL = 20 * time.Second // 兜底：超过这么久没结束就自动抬手

type dragManager struct {
	mu       sync.Mutex
	sessions map[string]*dragSession
}

type dragSession struct {
	conn   *touch.DragConn
	toPhys func(x, y int) (int, int) // 开始时定下的横竖屏坐标换算，整条拖拽一致（省得每帧查屏幕方向）
	timer  *time.Timer
}

// dragStart 右键按下：开始一次实时拖拽会话。
func (s *Service) dragStart(ctx context.Context, id string, x, y int) error {
	if !s.cfg.Sensors {
		return fmt.Errorf("没有虚拟触摸屏，用不了实时拖拽")
	}
	if err := s.requireRunning(ctx, id, true); err != nil {
		return err
	}
	info, err := s.docker.InspectContainer(ctx, containerName(id))
	if err != nil || info.State.Pid <= 0 {
		return fmt.Errorf("拿不到容器进程：%v", err)
	}
	ns := fmt.Sprintf("/proc/%d/ns/net", info.State.Pid)
	// 开始时定下坐标换算（横屏要把画面坐标转回触摸屏的物理坐标，rotate.go）
	toPhys := func(px, py int) (int, int) { return px, py }
	if st, err := s.screen(ctx, id, false); err == nil && st.rotation != 0 {
		stc := st
		toPhys = func(px, py int) (int, int) { return stc.toPhysical(px, py) }
	}
	px, py := toPhys(x, y)
	conn, err := touch.OpenDrag(ns, px, py)
	if err != nil {
		return err
	}
	s.drags.mu.Lock()
	defer s.drags.mu.Unlock()
	if s.drags.sessions == nil {
		s.drags.sessions = map[string]*dragSession{}
	}
	if old := s.drags.sessions[id]; old != nil { // 上一把没正常结束，先抬手
		old.stop()
		old.conn.Abort()
	}
	sess := &dragSession{conn: conn, toPhys: toPhys}
	sess.timer = time.AfterFunc(dragSessionTTL, func() { s.dragTimeout(id, sess) })
	s.drags.sessions[id] = sess
	return nil
}

// dragMove 鼠标移动：实时跟手。
func (s *Service) dragMove(id string, x, y int) error {
	s.drags.mu.Lock()
	sess := s.drags.sessions[id]
	s.drags.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("没有进行中的拖拽")
	}
	sess.timer.Reset(dragSessionTTL)
	px, py := sess.toPhys(x, y)
	sess.conn.Move(px, py)
	return nil
}

// dragEnd 松开右键：移到终点并抬手，结束会话。
func (s *Service) dragEnd(id string, x, y int) error {
	s.drags.mu.Lock()
	sess := s.drags.sessions[id]
	delete(s.drags.sessions, id)
	s.drags.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("没有进行中的拖拽")
	}
	sess.stop()
	px, py := sess.toPhys(x, y)
	sess.conn.End(px, py)
	return nil
}

// dragTimeout 兜底超时：自动抬手、清掉会话。
func (s *Service) dragTimeout(id string, sess *dragSession) {
	s.drags.mu.Lock()
	if s.drags.sessions[id] == sess {
		delete(s.drags.sessions, id)
	}
	s.drags.mu.Unlock()
	sess.conn.Abort()
}

func (g *dragSession) stop() {
	if g.timer != nil {
		g.timer.Stop()
	}
}
