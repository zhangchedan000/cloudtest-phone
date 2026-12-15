package phones

import (
	"context"
	"fmt"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/proxycheck"
)

// 时区 / 语言 / SIM 国家「跟随代理」靠的是代理的检测结果（出口 IP 在哪个国家、哪个时区）。
// 以前代理没点过「检测」就开机，结果是空的，时区就退回默认（美东），出口却在香港——一眼差异项。
// 现在开机和切换代理前，代理没检测过或结果太旧，就自动检测一次。

// proxyCheckMaxAge 检测结果多久算旧（出口 IP 可能会变）。
const proxyCheckMaxAge = 6 * time.Hour

const startupProxyRetries = 3

// SetProxyChecker 接上代理检测（由 API 层提供：检测并把结果存进 store）。
func (s *Service) SetProxyChecker(fn func(ctx context.Context, proxyID string) error) {
	s.proxyChecker = fn
}

// ensureProxyChecked 这台手机当前代理的检测结果没有 / 失败 / 太旧，就重新检测一次。
// 开机时只有超时才重试，切换代理仍用原来的单次检测流程。
func (s *Service) ensureProxyChecked(ctx context.Context, proxyID string, retries int) error {
	if s.proxyChecker == nil || proxyID == "" || proxyID == DirectDevProxyID {
		return nil
	}
	st := s.store.Snapshot()
	px := st.Proxy(proxyID)
	if px == nil {
		return fmt.Errorf("%w：代理不存在", ErrBlocked)
	}
	if c := px.Check; c != nil && c.OK && c.Timezone != "" && time.Since(c.CheckedAt) < proxyCheckMaxAge {
		return nil
	}
	if retries > 0 {
		ctx = proxycheck.SingleAttempt(ctx)
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := s.proxyChecker(cctx, proxyID)
		if err == nil {
			err = cctx.Err()
		}
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			// 连通性结果写在 store 中，开机调用方还会按最新状态完整检查。
			return nil
		}
		if !proxycheck.IsTimeout(err) {
			return fmt.Errorf("%w：代理检测失败：%w", ErrBlocked, err)
		}
		if attempt >= retries {
			return fmt.Errorf("%w：代理检测连续 %d 次超时", ErrBlocked, attempt+1)
		}
	}
}
