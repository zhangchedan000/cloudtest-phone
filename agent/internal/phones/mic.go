package phones

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// 电脑麦克风说话进手机（2026-12-07 用户要求，声音转发的第 2 步）。
//
// 管理页把麦克风声音（PCM s16le、48 kHz、单声道）一小段一小段 POST 过来（约 0.1 秒一段），管家写进手机里
// 小程序（同一个 pp-audio.dex 的 mic 模式）的标准输入；小程序用安卓自带的「录音注入」把它塞给手机里正在录音的 App
// （录音机、语音输入、通话……），见 Audio.java。不改镜像、不重启手机；小程序一退，手机的录音自动恢复原样（静音）。
// 每台手机同时一路；MicIdle 没有新数据就自动停（管理页关了 / 断网）。

// MicIdle 多久没收到麦克风数据就停掉这一路。
const MicIdle = 3 * time.Second

// ErrMicStopped 这一路已经停了（被别的窗口顶掉、手机那头退出），管理页重新发就会重新开。
var ErrMicStopped = errors.New("麦克风这一路已经停了")

type micSession struct {
	in     io.WriteCloser
	cancel context.CancelFunc
	last   time.Time
	done   chan struct{}
	writeM sync.Mutex // 一次只写一段，保证顺序
}

type micTracker struct {
	mu  sync.Mutex
	cur map[string]*micSession
}

func (t *micTracker) get(id string) *micSession {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.cur[id]
	if m != nil {
		select {
		case <-m.done:
			delete(t.cur, id)
			return nil
		default:
		}
	}
	return m
}

func (t *micTracker) set(id string, m *micSession) (old *micSession) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cur == nil {
		t.cur = map[string]*micSession{}
	}
	old = t.cur[id]
	t.cur[id] = m
	return old
}

func (t *micTracker) remove(id string, m *micSession) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cur[id] != m {
		return false
	}
	delete(t.cur, id)
	return true
}

// startMic 在手机里开麦克风小程序。
func (s *Service) startMic(ctx context.Context, id string) (*micSession, error) {
	if err := s.requireRunning(ctx, id, true); err != nil {
		return nil, err
	}
	name := containerName(id)
	dex, sh, err := s.ensureAudioTool(ctx, name)
	if err != nil {
		return nil, err
	}
	stop := func() { _, _ = s.run.Run(context.Background(), "docker", "exec", name, "pkill", "-f", micTag) }
	stop() // 手机里残留的旧一路
	pctx, cancel := context.WithCancel(context.Background())
	cmd := s.phoneCommand(pctx, id, "sh", sh, dex, "mic", "0", micTag)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("启动麦克风失败：%w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("启动麦克风失败：%w", err)
	}
	m := &micSession{in: in, cancel: cancel, last: time.Now(), done: make(chan struct{})}
	if old := s.mic.set(id, m); old != nil {
		old.close()
	}
	go func() { // 手机那头退出
		_ = cmd.Wait()
		cancel()
		close(m.done)
		if s.mic.remove(id, m) {
			stop()
		}
	}()
	go func() { // 没新数据就停
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-m.done:
				return
			case <-t.C:
				m.writeM.Lock()
				idle := time.Since(m.last) > MicIdle
				m.writeM.Unlock()
				if idle {
					s.mic.remove(id, m)
					m.close()
					return
				}
			}
		}
	}()
	return m, nil
}

// close 关掉标准输入（小程序读到结尾自己退、撤掉录音注入），再取消命令兜底。
func (m *micSession) close() {
	_ = m.in.Close()
	go func() {
		select {
		case <-m.done:
		case <-time.After(2 * time.Second):
			m.cancel()
		}
	}()
}

// MicPush 把一段麦克风声音（PCM s16le、48 kHz、单声道）送进手机；这台手机还没开就先开。
func (s *Service) MicPush(ctx context.Context, id string, pcm []byte) error {
	m := s.mic.get(id)
	if m == nil {
		var err error
		if m, err = s.startMic(ctx, id); err != nil {
			return err
		}
	}
	m.writeM.Lock()
	defer m.writeM.Unlock()
	m.last = time.Now()
	if len(pcm)%2 == 1 {
		pcm = pcm[:len(pcm)-1]
	}
	// 小程序一直在读，正常写入是瞬间的；万一手机那头卡住，最多等 MicWriteTimeout 就把这一路关掉，别让请求一直挂着。
	done := make(chan error, 1)
	go func() { _, err := m.in.Write(pcm); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			return ErrMicStopped
		}
		return nil
	case <-time.After(MicWriteTimeout):
		s.mic.remove(id, m)
		m.close()
		return ErrMicStopped
	}
}

// MicWriteTimeout 写一段麦克风声音最多等多久。
const MicWriteTimeout = 2 * time.Second

// MicStop 停掉这台手机的麦克风（管理页点了关）。
func (s *Service) MicStop(id string) {
	if m := s.mic.get(id); m != nil && s.mic.remove(id, m) {
		m.close()
	}
}
