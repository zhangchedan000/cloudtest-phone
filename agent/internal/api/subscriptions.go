package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	netcfg "github.com/zhangchedan000/prism-phone/agent/internal/network"
	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 订阅自动更新（2026-12-04，踩坑 #215）：机场隔一阵会换服务器 IP，用户电脑上的客户端自动更新订阅一直能用，
// 板子上一次性导入的节点却还指着旧地址、全部失效。现在「用订阅地址导入」会把地址记成一条订阅（代理页「订阅」），
// 定时自动重拉（main.go 里每 6 小时），按节点名原地更新地址（SyncSubscription），手机的代理绑定不用动。

// fetchSubNodes 下载并解析订阅（测试里可替换）。
// 顺带取出订阅自己下发的「节点地址怎么解析」（踩坑 #265），存在订阅那一条上，生成 mihomo 配置时原样合进去。
var fetchSubNodes = func(ctx context.Context, u string) ([]netcfg.Node, []string, *store.SubDNS, error) {
	body, err := netcfg.FetchSubscription(ctx, u)
	if err != nil {
		return nil, nil, nil, err
	}
	nodes, skipped, err := netcfg.ParseSubscriptionWithProviders(ctx, body, netcfg.FetchSubscription)
	return nodes, skipped, netcfg.ParseSubDNS(body, nodes), err
}

// upsertSubscription 按订阅地址找到（或新建）那条订阅记录，返回它的 ID。
func (s *Server) upsertSubscription(u, note string) (string, error) {
	var id string
	err := s.store.Update(func(st *store.State) error {
		for i := range st.Proxies {
			if st.Proxies[i].Protocol == "subscription" && st.Proxies[i].Address == u {
				id = st.Proxies[i].ID
				if note != "" {
					st.Proxies[i].Name = note
				}
				return nil
			}
		}
		name := note
		if name == "" {
			name = "订阅"
			if pu, err := url.Parse(u); err == nil && pu.Hostname() != "" {
				name = "订阅 " + pu.Hostname()
			}
		}
		id = st.FreeID("sub-" + time.Now().Format("060102150405"))
		st.Proxies = append(st.Proxies, store.Proxy{ID: id, Name: name, Protocol: "subscription", Address: u})
		return nil
	})
	return id, err
}

// RefreshSubscription 重拉一条订阅并合并进代理库，结果记在订阅那条的 SubStatus 上。
// 下载 / 解析失败时只记错误，不动已有节点。
func (s *Server) RefreshSubscription(ctx context.Context, id string) (store.SubStatus, []string, error) {
	st := s.store.Snapshot()
	px := st.Proxy(id)
	if px == nil {
		return store.SubStatus{}, nil, store.ErrNotFound
	}
	if px.Protocol != "subscription" {
		return store.SubStatus{}, nil, fmt.Errorf("这条不是订阅")
	}
	u, note := px.Address, px.Name
	nodes, skipped, subDNS, ferr := fetchSubNodes(ctx, u)
	var res store.SubStatus
	stamp := time.Now().Format("060102150405")
	err := s.store.Update(func(st *store.State) error {
		if ferr == nil {
			res = netcfg.SyncSubscription(st, id, note, nodes, func(i int) string { return fmt.Sprintf("p-%s-%03d", stamp, i) })
			res.OK = true
		} else {
			res.Error = ferr.Error()
		}
		res.UpdatedAt = time.Now()
		for i := range st.Proxies {
			if st.Proxies[i].ID == id {
				r := res
				st.Proxies[i].SubStatus = &r
				if ferr == nil {
					st.Proxies[i].SubDNS = subDNS // 订阅这次没带就清掉，跟着订阅走
				}
				return nil
			}
		}
		return store.ErrNotFound
	})
	if err != nil {
		return res, skipped, err
	}
	if ferr != nil {
		return res, skipped, ferr
	}
	return res, skipped, nil
}

func (s *Server) refreshSubscription(w http.ResponseWriter, r *http.Request) {
	res, skipped, err := s.RefreshSubscription(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": res, "skipped": skipped})
}

// RunSubscriptionRefresh 后台每 every 把所有订阅重拉一遍（开机后先等 first）。
func (s *Server) RunSubscriptionRefresh(ctx context.Context, first, every time.Duration) {
	wait := first
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = every
		for _, p := range s.store.Snapshot().Proxies {
			if p.Protocol != "subscription" || !strings.HasPrefix(p.Address, "http") {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			res, _, err := s.RefreshSubscription(cctx, p.ID)
			cancel()
			if err != nil {
				log.Printf("订阅「%s」自动更新失败：%v", p.Name, err)
			} else if res.Added+res.Updated+res.Removed > 0 {
				log.Printf("订阅「%s」自动更新：%d 个节点，新加 %d、改地址 %d、删 %d", p.Name, res.Nodes, res.Added, res.Updated, res.Removed)
			}
		}
	}
}
