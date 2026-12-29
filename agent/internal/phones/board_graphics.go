package phones

import (
	"fmt"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

var errBoardGPU = fmt.Errorf("%w：板载 GPU 兼容模式仅支持使用硬件渲染的安卓 15、16 商店版", ErrInvalid)

func (s *Service) canUseBoardGPU(p store.Phone) bool {
	return s.cfg.GPUMode == "host" && managed(p)
}

func (s *Service) boardGraphics(p store.Phone) bool {
	return p.BoardGPU && s.canUseBoardGPU(p)
}

func (m Model) hasRenderer() bool {
	return m.Disguised() && m.GPU != nil && m.GPU.Renderer != ""
}

// StoreGPUModes is computed on this host, never trusted from a profile.
// Validation targets and available images constrain Android versions separately.
func (s *Service) StoreGPUModes(m Model) []string {
	modes := []string{}
	if s.cfg.GPUFamily == "software" || m.GPUFamily == s.cfg.GPUFamily || m.hasRenderer() {
		modes = append(modes, "default")
	}
	if s.cfg.GPUMode == "host" {
		modes = append(modes, "board")
	}
	return modes
}

// Keep display HAL bindings and the shared catalog intact. Only the runtime
// EGL, Vulkan, device node and GPU info paths consume this read-only view.
func (s *Service) graphicsModel(p store.Phone) *Model {
	m := s.model(p.ModelID)
	if m == nil || !s.boardGraphics(p) {
		return m
	}
	view := *m
	view.GPU = nil
	view.GPUFamily = s.cfg.GPUFamily
	return &view
}
