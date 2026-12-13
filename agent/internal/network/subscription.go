package network

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 订阅：把订阅里的节点拆成代理库里的一条条代理（每台云手机固定用其中一个节点）。
// 支持两种常见格式：Clash YAML（有 proxies:）、base64 / 明文的分享链接列表（一行一个）。

// Node 订阅里的一个节点，已经转成代理库的样子（还没分配 ID）。
type Node struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
}

// supportedClashTypes mihomo 支持、我们也愿意放进配置的节点类型。
// anytls 需要 mihomo ≥ v1.19（阿什本 v1.19.34 已验证 mihomo -t 通过），很多机场的住宅/家宽节点是这个。
var supportedClashTypes = map[string]bool{
	"ss": true, "vmess": true, "vless": true, "trojan": true, "hysteria2": true, "socks5": true, "http": true, "tuic": true, "anytls": true,
}

// ParseSubscription 解析订阅内容；认不出的节点跳过并说明原因。
func ParseSubscription(body string) (nodes []Node, skipped []string, err error) {
	text := strings.TrimSpace(body)
	if text == "" {
		return nil, nil, fmt.Errorf("订阅内容是空的")
	}
	if strings.Contains(text, "proxies:") {
		return parseClash(text)
	}
	if !strings.Contains(text, "://") {
		decoded, derr := b64(text)
		if derr != nil {
			return nil, nil, fmt.Errorf("认不出订阅格式（既不是 Clash YAML，也不是分享链接列表）")
		}
		text = decoded
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		scheme, _, ok := strings.Cut(line, "://")
		if !ok {
			skipped = append(skipped, "不是链接："+short(line))
			continue
		}
		if _, err := linkOutbound("check", line); err != nil {
			skipped = append(skipped, short(line)+"："+err.Error())
			continue
		}
		nodes = append(nodes, Node{Name: linkName(line), Protocol: strings.ToLower(scheme), Address: line})
	}
	if len(nodes) == 0 {
		return nil, skipped, fmt.Errorf("订阅里没有能用的节点")
	}
	return nodes, skipped, nil
}

func parseClash(text string) ([]Node, []string, error) {
	nodes, skipped := parseClashNodes(text)
	if len(nodes) == 0 {
		return nil, skipped, fmt.Errorf("订阅里没有能用的节点")
	}
	return nodes, skipped, nil
}

// parseClashNodes 解析 Clash 配置顶层 proxies，空列表不当错误（可能节点挂在 proxy-providers 里）。
func parseClashNodes(text string) (nodes []Node, skipped []string) {
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, nil
	}
	for _, p := range doc.Proxies {
		name := strings.TrimSpace(fmt.Sprint(p["name"]))
		typ := strings.ToLower(fmt.Sprint(p["type"]))
		if !supportedClashTypes[typ] {
			skipped = append(skipped, fmt.Sprintf("%s：%s 类型不支持", name, typ))
			continue
		}
		if fmt.Sprint(p["server"]) == "" || p["port"] == nil {
			skipped = append(skipped, name+"：缺地址或端口")
			continue
		}
		raw, err := json.Marshal(p)
		if err != nil {
			skipped = append(skipped, name+"：内容不对")
			continue
		}
		nodes = append(nodes, Node{Name: name, Protocol: "clash", Address: string(raw)})
	}
	return nodes, skipped
}

// clashProviderURLs 取出 Clash 配置里 http 类型 proxy-provider 的下载地址。
// 很多机场（如 OpenClash 订阅）顶层 proxies 是空的，真正的节点挂在这些二级地址上。
func clashProviderURLs(text string) []string {
	if !strings.Contains(text, "proxy-providers:") {
		return nil
	}
	var doc struct {
		ProxyProviders map[string]struct {
			Type string `yaml:"type"`
			URL  string `yaml:"url"`
		} `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil
	}
	var urls []string
	for _, pv := range doc.ProxyProviders {
		if strings.EqualFold(strings.TrimSpace(pv.Type), "http") && strings.TrimSpace(pv.URL) != "" {
			urls = append(urls, strings.TrimSpace(pv.URL))
		}
	}
	return urls
}

// FetchFunc 下载一个订阅 / provider 地址的内容（实参一般是 FetchSubscription）。
type FetchFunc func(ctx context.Context, url string) (string, error)

// ParseSubscriptionWithProviders 在 ParseSubscription 的基础上，自动跟进 Clash 配置里的
// proxy-providers：顶层没节点时（机场常把节点挂在 provider 的二级地址上），逐个下载 provider
// 再解析，合并去重。fetch 为 nil 或订阅里没有 provider 时，行为和 ParseSubscription 一致。
func ParseSubscriptionWithProviders(ctx context.Context, body string, fetch FetchFunc) (nodes []Node, skipped []string, err error) {
	text := strings.TrimSpace(body)
	if text == "" {
		return nil, nil, fmt.Errorf("订阅内容是空的")
	}
	providers := clashProviderURLs(text)
	// 先尽量收顶层节点。顶层没节点但有 provider 是正常的，继续跟进 provider。
	if n, s, e := ParseSubscription(text); e == nil {
		nodes, skipped = n, s
	} else if len(providers) == 0 {
		return nil, nil, e
	}
	// 跟进 proxy-providers（逐个下载再解析）。
	if fetch != nil {
		seen := map[string]bool{}
		for _, u := range providers {
			if seen[u] {
				continue
			}
			seen[u] = true
			pb, fe := fetch(ctx, u)
			if fe != nil {
				skipped = append(skipped, "provider "+short(u)+"："+fe.Error())
				continue
			}
			pn, ps, pe := ParseSubscription(pb)
			skipped = append(skipped, ps...)
			if pe != nil {
				skipped = append(skipped, "provider "+short(u)+"："+pe.Error())
				continue
			}
			nodes = append(nodes, pn...)
		}
	}
	nodes = dedupeNodes(nodes)
	if len(nodes) == 0 {
		return nil, skipped, fmt.Errorf("订阅里没有能用的节点")
	}
	return nodes, skipped, nil
}

// ParseSubDNS 取出订阅（Clash 配置）里「节点地址怎么解析」的设置（踩坑 #265）。通用规则、不认具体机场，
// 订阅用哪种写法都认，给什么就照着用；订阅什么都没说的返回 nil，照旧走管家自己的解析：
//  1. dns.proxy-server-nameserver-policy：哪些节点域名用哪些 DNS，原样保留；
//  2. 顶层 hosts：域名 → 地址 / 别名，原样保留；
//  3. dns.nameserver-policy 里正好是本订阅节点域名（或 hosts 指向的域名）的条目，当节点解析规则用；
//  4. dns.proxy-server-nameserver 指向订阅自己的 DNS（127.0.0.1 之类，意思是「节点地址用我 dns 里的 nameserver 查」）：
//     本订阅的节点域名和 hosts 指向的域名，都用它 dns.nameserver 里的服务器查。
//     指向普通公共 DNS 的不管（管家原来的解析就够，免得把现在能用的节点改坏）。
//
// nodes 是这次从订阅里解析出来的节点（取它们的服务器域名）。
func ParseSubDNS(body string, nodes []Node) *store.SubDNS {
	if !strings.Contains(body, "dns:") && !strings.Contains(body, "hosts:") {
		return nil
	}
	var doc struct {
		DNS struct {
			Policy      map[string]any `yaml:"proxy-server-nameserver-policy"`
			NSPolicy    map[string]any `yaml:"nameserver-policy"`
			ServerNS    any            `yaml:"proxy-server-nameserver"`
			Nameservers any            `yaml:"nameserver"`
		} `yaml:"dns"`
		Hosts map[string]any `yaml:"hosts"`
	}
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		return nil
	}
	out := &store.SubDNS{ServerPolicy: strList(doc.DNS.Policy), Hosts: strList(doc.Hosts)}
	if out.ServerPolicy == nil {
		out.ServerPolicy = map[string][]string{}
	}
	// 本订阅要解析的节点域名：节点服务器域名 + hosts 指过去的域名
	var names []string
	seen := map[string]bool{}
	add := func(h string) {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" && !seen[h] && net.ParseIP(h) == nil && strings.Contains(h, ".") && !strings.ContainsAny(h, " :/\"'{}[]") {
			seen[h] = true
			names = append(names, h)
		}
	}
	for _, n := range nodes {
		add(nodeServer(n))
	}
	for _, vs := range out.Hosts {
		for _, v := range vs {
			add(v)
		}
	}
	setIfMissing := func(name string, ns []string) {
		if _, ok := out.ServerPolicy[name]; !ok && len(ns) > 0 {
			out.ServerPolicy[name] = ns
		}
	}
	// 3. nameserver-policy 里正好写了节点域名的
	nsPolicy := strList(doc.DNS.NSPolicy)
	for _, name := range names {
		setIfMissing(name, nsPolicy[name])
	}
	// 4. 「节点地址用我自己的 DNS 查」
	if serverNS := anyList(doc.DNS.ServerNS); len(serverNS) > 0 && pointsToSelf(serverNS) {
		var own []string
		for _, ns := range anyList(doc.DNS.Nameservers) {
			if !pointsToSelf([]string{ns}) {
				own = append(own, ns)
			}
		}
		for _, name := range names {
			setIfMissing(name, own)
		}
	}
	if len(out.ServerPolicy) == 0 {
		out.ServerPolicy = nil
	}
	if len(out.ServerPolicy) == 0 && len(out.Hosts) == 0 {
		return nil
	}
	return out
}

// nodeServer 节点的服务器地址（Clash 节点取 server，分享链接取主机名）。
func nodeServer(n Node) string {
	if n.Protocol == "clash" {
		var m map[string]any
		if json.Unmarshal([]byte(n.Address), &m) == nil {
			if s, ok := m["server"].(string); ok {
				return s
			}
		}
		return ""
	}
	if u, err := neturl.Parse(n.Address); err == nil {
		return u.Hostname()
	}
	return ""
}

// anyList YAML 里「字符串或字符串列表」统一成列表。
func anyList(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{strings.TrimSpace(x)}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "\n\r") {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

// pointsToSelf DNS 地址是不是指向本机（订阅客户端自己开的 DNS 监听）。
func pointsToSelf(list []string) bool {
	for _, s := range list {
		l := strings.ToLower(s)
		for _, local := range []string{"127.0.0.1", "localhost", "0.0.0.0", "[::1]"} {
			if strings.Contains(l, local) {
				return true
			}
		}
	}
	return false
}

// strList 把 YAML 里「键 → 字符串或字符串列表」统一成键 → 列表；键或值不像样的丢掉（防止写坏 mihomo 配置）。
func strList(in map[string]any) map[string][]string {
	out := map[string][]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		if k == "" || strings.ContainsAny(k, " \t\n\"'{}[]") {
			continue
		}
		var vals []string
		switch x := v.(type) {
		case string:
			vals = []string{x}
		case []any:
			for _, e := range x {
				if s, ok := e.(string); ok {
					vals = append(vals, s)
				}
			}
		}
		var clean []string
		for _, s := range vals {
			if s = strings.TrimSpace(s); s != "" && !strings.ContainsAny(s, "\n\r") {
				clean = append(clean, s)
			}
		}
		if len(clean) > 0 {
			out[k] = clean
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// dedupeNodes 按地址去重（同一节点可能既在顶层又在 provider 里）。
func dedupeNodes(in []Node) []Node {
	seen := map[string]bool{}
	out := make([]Node, 0, len(in))
	for _, n := range in {
		if strings.TrimSpace(n.Address) == "" || seen[n.Address] {
			continue
		}
		seen[n.Address] = true
		out = append(out, n)
	}
	return out
}

// linkName 分享链接 # 后面是节点名（vmess 的名字在 JSON 的 ps 里）。
func linkName(link string) string {
	if strings.HasPrefix(strings.ToLower(link), "vmess://") {
		if raw, err := b64(strings.TrimPrefix(link, link[:8])); err == nil {
			var v map[string]any
			if json.Unmarshal([]byte(raw), &v) == nil && v["ps"] != nil {
				return fmt.Sprint(v["ps"])
			}
		}
	}
	if _, frag, ok := strings.Cut(link, "#"); ok {
		if name, err := urlUnescape(frag); err == nil && name != "" {
			return name
		}
	}
	return short(link)
}

func short(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}

// OutProxy 管家自己上网的本地代理（pp-out 入口，例如 http://127.0.0.1:7897）；空 = 只直连。main 里设置。
var OutProxy string

// FetchSubscription 下载订阅。带 clash 的 User-Agent，很多机场会因此返回 Clash YAML（节点信息更全）。
func FetchSubscription(ctx context.Context, url string) (string, error) {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return "", fmt.Errorf("订阅地址要以 http:// 或 https:// 开头")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("订阅地址不对")
	}
	req.Header.Set("User-Agent", "clash.meta")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil && OutProxy != "" && ctx.Err() == nil {
		// 直连不通（板子在国内、订阅地址在国外被墙等）：走管家自己上网的入口 pp-out 再试一次（2026-12-07）。
		// 先直连是因为不少机场不让从自家节点拉订阅。
		if pu, perr := neturl.Parse(OutProxy); perr == nil {
			resp, err = (&http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}).Do(req.Clone(ctx))
		}
	}
	if err != nil {
		return "", fmt.Errorf("下载订阅失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载订阅失败：服务器返回 %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return "", fmt.Errorf("下载订阅失败：%v", err)
	}
	return string(b), nil
}

// ImportNodes 把节点加进代理库：同样地址的跳过；返回新加的代理。
// newID 给出想用的 ID，已经被占用时自动加后缀（同一秒导入两次不会撞 ID）。
func ImportNodes(st *store.State, nodes []Node, note string, newID func(int) string) []store.Proxy {
	existing := map[string]bool{}
	for _, p := range st.Proxies {
		existing[p.Address] = true
	}
	var added []store.Proxy
	for i, n := range nodes {
		if existing[n.Address] {
			continue
		}
		existing[n.Address] = true
		px := store.Proxy{ID: st.FreeID(newID(i)), Name: n.Name, Protocol: n.Protocol, Address: n.Address, Note: note}
		st.Proxies = append(st.Proxies, px)
		added = append(added, px)
	}
	return added
}

// SyncSubscription 订阅自动更新（2026-12-04，踩坑 #215）：把订阅 subID 这次拉到的节点合并进代理库。
//   - 按节点名对上已有节点：地址变了（机场换了服务器 IP）就原地改地址、清掉旧检测结果——ID 不变，手机的绑定不用动；
//   - 老版本导入的节点（没记订阅）名字对得上、且同名只有一条的，认领过来一起更新；
//   - 对不上的新节点加进来（和库里已有的完全相同就跳过）；
//   - 本订阅以前有、这次没了的：没手机在用就删，有手机在用先留着（检测会显示失效，换了代理再删）。
func SyncSubscription(st *store.State, subID, note string, nodes []Node, newID func(int) string) store.SubStatus {
	res := store.SubStatus{Nodes: len(nodes)}
	bound := map[string]bool{}
	for _, ph := range st.Phones {
		bound[ph.ProxyID] = true
		for _, id := range ph.ProxyIDs {
			bound[id] = true
		}
	}
	mine := map[string][]int{}   // 本订阅的节点：名字 → 下标
	legacy := map[string][]int{} // 老版本导入、没记订阅的 Clash 节点
	addrIdx := map[string]int{}
	for i, p := range st.Proxies {
		addrIdx[p.Address] = i
		switch {
		case p.Protocol == "subscription":
		case p.Sub == subID:
			mine[p.Name] = append(mine[p.Name], i)
		case p.Sub == "" && p.Protocol == "clash":
			legacy[p.Name] = append(legacy[p.Name], i)
		}
	}
	seen := map[int]bool{}
	for k, n := range nodes {
		idx := -1
		if l := mine[n.Name]; len(l) > 0 {
			idx, mine[n.Name] = l[0], l[1:]
		} else if l := legacy[n.Name]; len(l) == 1 {
			idx, legacy[n.Name] = l[0], nil
		}
		if idx >= 0 && !seen[idx] {
			seen[idx] = true
			p := &st.Proxies[idx]
			p.Sub, p.Name = subID, n.Name
			if p.Address != n.Address || p.Protocol != n.Protocol {
				p.Address, p.Protocol, p.Check = n.Address, n.Protocol, nil
				addrIdx[n.Address] = idx
				res.Updated++
			}
			continue
		}
		if j, ok := addrIdx[n.Address]; ok { // 库里已经有一模一样的（手动加的 / 别的订阅）：不重复加
			if st.Proxies[j].Sub == "" || st.Proxies[j].Sub == subID {
				st.Proxies[j].Sub = subID
				seen[j] = true
			}
			continue
		}
		st.Proxies = append(st.Proxies, store.Proxy{ID: st.FreeID(newID(k)), Name: n.Name, Protocol: n.Protocol, Address: n.Address, Note: note, Sub: subID})
		addrIdx[n.Address] = len(st.Proxies) - 1
		seen[len(st.Proxies)-1] = true
		res.Added++
	}
	keep := st.Proxies[:0]
	for i, p := range st.Proxies {
		if p.Sub == subID && p.Protocol != "subscription" && !seen[i] {
			if !bound[p.ID] {
				res.Removed++
				continue
			}
			res.Kept++
		}
		keep = append(keep, p)
	}
	st.Proxies = keep
	return res
}
