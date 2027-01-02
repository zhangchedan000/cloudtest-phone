package phones

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zhangchedan000/prism-phone/agent/internal/store"
)

// 虚拟定位（2026-11-27 用户要求，对齐魔云腾）：给手机设一个假的 GPS 位置，App 读定位就是这个点。
//
// 做法：用安卓自带的「测试定位 provider」（`cmd location providers`，不装 App）。给 shell 加一次
// mock_location 权限，就能往 gps / network / fused 三个 provider 塞位置——fused 是谷歌服务和多数 App 用的。
// 位置会定时重推（RunLocationRefresh），保持「新鲜」，不然有的 App 嫌定位太旧不认。
// 开了真 SELinux 的手机，这些命令走 docker exec 会自动转到命令小助手（和别的命令一样）。

// locReady 管家这次运行里已经建好测试定位源的手机（id → true）。
var locReady sync.Map

// mockProviders 要设的三个定位源。
var mockProviders = []string{"gps", "network", "fused"}

// locationScript 生成设测试定位的脚本。first=true 连 provider 创建/开关/权限一起做；false 只刷新位置。
func locationScript(lat, lng float64, first bool) string {
	loc := strconv.FormatFloat(lat, 'f', 6, 64) + "," + strconv.FormatFloat(lng, 'f', 6, 64)
	var b strings.Builder
	if first {
		b.WriteString("cmd location set-location-enabled true\n")
		b.WriteString("appops set com.android.shell android:mock_location allow\n")
		for _, p := range mockProviders {
			fmt.Fprintf(&b, "cmd location providers add-test-provider %s\n", p)
			fmt.Fprintf(&b, "cmd location providers set-test-provider-enabled %s true\n", p)
		}
	}
	for _, p := range mockProviders {
		fmt.Fprintf(&b, "cmd location providers set-test-provider-location %s --location %s --accuracy 12\n", p, loc)
	}
	return b.String()
}

// pushLocation 把位置塞进手机（在跑才有意义）。
func (s *Service) pushLocation(ctx context.Context, id string, lat, lng float64, first bool) error {
	out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", locationScript(lat, lng, first))
	if err != nil {
		return fmt.Errorf("设虚拟定位失败：%v %s", err, strings.TrimSpace(out))
	}
	if first {
		locReady.Store(id, true)
	}
	return nil
}

// removeMock 撤掉测试定位（关定位时用）。
func (s *Service) removeMock(ctx context.Context, id string) {
	var b strings.Builder
	for _, p := range mockProviders {
		fmt.Fprintf(&b, "cmd location providers remove-test-provider %s\n", p)
	}
	_, _ = s.run.Run(ctx, "docker", "exec", containerName(id), "sh", "-c", b.String())
}

// countryCenter 没单独设虚拟定位时用的默认位置：代理出口国家的主要城市（功能体检 2027-01-02：
// 不设的话 App 连 gps 定位源都没有，地图 / 天气这类拿不到位置）。
var countryCenter = map[string][2]float64{
	"US": {34.0522, -118.2437}, "CA": {43.6532, -79.3832}, "MX": {19.4326, -99.1332}, "BR": {-23.5505, -46.6333},
	"AR": {-34.6037, -58.3816}, "CL": {-33.4489, -70.6693}, "CO": {4.7110, -74.0721}, "PE": {-12.0464, -77.0428},
	"GB": {51.5074, -0.1278}, "IE": {53.3498, -6.2603}, "DE": {50.1109, 8.6821}, "FR": {48.8566, 2.3522},
	"NL": {52.3676, 4.9041}, "BE": {50.8503, 4.3517}, "ES": {40.4168, -3.7038}, "PT": {38.7223, -9.1393},
	"IT": {41.9028, 12.4964}, "CH": {47.3769, 8.5417}, "AT": {48.2082, 16.3738}, "SE": {59.3293, 18.0686},
	"NO": {59.9139, 10.7522}, "DK": {55.6761, 12.5683}, "FI": {60.1699, 24.9384}, "PL": {52.2297, 21.0122},
	"CZ": {50.0755, 14.4378}, "RO": {44.4268, 26.1025}, "GR": {37.9838, 23.7275}, "TR": {41.0082, 28.9784},
	"RU": {55.7558, 37.6173}, "UA": {50.4501, 30.5234}, "IL": {32.0853, 34.7818}, "AE": {25.2048, 55.2708},
	"SA": {24.7136, 46.6753}, "EG": {30.0444, 31.2357}, "ZA": {-26.2041, 28.0473}, "NG": {6.5244, 3.3792},
	"KE": {-1.2921, 36.8219}, "IN": {19.0760, 72.8777}, "PK": {24.8607, 67.0011}, "BD": {23.8103, 90.4125},
	"CN": {31.2304, 121.4737}, "HK": {22.3193, 114.1694}, "MO": {22.1987, 113.5439}, "TW": {25.0330, 121.5654},
	"JP": {35.6762, 139.6503}, "KR": {37.5665, 126.9780}, "SG": {1.3521, 103.8198}, "MY": {3.1390, 101.6869},
	"TH": {13.7563, 100.5018}, "VN": {10.8231, 106.6297}, "PH": {14.5995, 120.9842}, "ID": {-6.2088, 106.8456},
	"AU": {-33.8688, 151.2093}, "NZ": {-36.8485, 174.7633},
}

// effectiveLocation 这台手机实际推进去的位置：设了虚拟定位用设的，没设按代理出口国家；都没有返回 nil。
func effectiveLocation(p store.Phone, st store.State) *store.LatLng {
	if p.Location != nil {
		return p.Location
	}
	if px := st.Proxy(p.ProxyID); px != nil && px.Check != nil {
		if c, ok := countryCenter[strings.ToUpper(px.Check.Country)]; ok {
			return &store.LatLng{Lat: c[0], Lng: c[1]}
		}
	}
	return nil
}

// applyLocation 开机后重设这台手机的虚拟定位（settings.go 的开机后流程调它）。
func (s *Service) applyLocation(ctx context.Context, id string) {
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil || !s.isRunning(ctx, id) {
		return
	}
	if l := effectiveLocation(*p, st); l != nil {
		_ = s.pushLocation(ctx, id, l.Lat, l.Lng, true)
	}
}

// GetLocation 这台手机当前设的虚拟定位；没设返回 nil。
func (s *Service) GetLocation(id string) (*store.LatLng, error) {
	st := s.store.Snapshot()
	p, err := st.Phone(id)
	if err != nil {
		return nil, err
	}
	return p.Location, nil
}

// SetLocation 设虚拟定位（经纬度），存下来并马上生效（在跑的话）。
func (s *Service) SetLocation(ctx context.Context, id string, lat, lng float64) error {
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return fmt.Errorf("%w：经纬度超出范围", ErrInvalid)
	}
	if err := s.store.Update(func(st *store.State) error {
		p, err := st.Phone(id)
		if err != nil {
			return err
		}
		p.Location = &store.LatLng{Lat: lat, Lng: lng}
		return nil
	}); err != nil {
		return err
	}
	if s.isRunning(ctx, id) && s.bootDone(ctx, id) { // 还在开机的：开机后的设置流程会设
		return s.pushLocation(ctx, id, lat, lng, true)
	}
	return nil
}

// ClearLocation 关掉虚拟定位。
func (s *Service) ClearLocation(ctx context.Context, id string) error {
	if err := s.store.Update(func(st *store.State) error {
		p, err := st.Phone(id)
		if err != nil {
			return err
		}
		p.Location = nil
		return nil
	}); err != nil {
		return err
	}
	if s.isRunning(ctx, id) && s.bootDone(ctx, id) {
		// 关掉单独设的位置：回到按代理国家的默认位置；连默认都没有才撤掉测试定位
		st := s.store.Snapshot()
		if p, err := st.Phone(id); err == nil {
			if l := effectiveLocation(*p, st); l != nil {
				return s.pushLocation(ctx, id, l.Lat, l.Lng, true)
			}
		}
		s.removeMock(ctx, id)
	}
	return nil
}

// RunLocationRefresh 定时给所有「设了虚拟定位且在跑」的手机重推位置，保持定位新鲜（main.go 起）。
func (s *Service) RunLocationRefresh(ctx context.Context, every time.Duration) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
			st := s.store.Snapshot()
			for _, p := range st.Phones {
				l := effectiveLocation(p, st)
				if l == nil {
					continue
				}
				c, cancel := context.WithTimeout(ctx, 10*time.Second)
				if s.isRunning(c, p.ID) {
					// 管家重启后第一次推：连定位源一起建（老手机开机时可能还没有默认定位）
					// 定位源只在开机完成后建：开机中途抢先建了同名的 gps 测试源，系统随后加真 gps 源时
					// checkState 失败，system_server 整个崩掉重启（功能体检复测 2027-01-02 抓到）。
					// 开机后的设置流程（applyLocation）会建；这里只补「管家重启前就开着的手机」。
					if _, done := locReady.Load(p.ID); done {
						_ = s.pushLocation(c, p.ID, l.Lat, l.Lng, false)
					} else if s.bootDone(c, p.ID) {
						_ = s.pushLocation(c, p.ID, l.Lat, l.Lng, true)
					}
				}
				cancel()
			}
		}
	}
}

// bootDone 手机里安卓开机完成了吗（sys.boot_completed=1）。
func (s *Service) bootDone(ctx context.Context, id string) bool {
	out, err := s.run.Run(ctx, "docker", "exec", containerName(id), "getprop", "sys.boot_completed")
	return err == nil && strings.TrimSpace(out) == "1"
}
