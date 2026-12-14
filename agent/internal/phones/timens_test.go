package phones

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// epDocker 假 Docker 加上「读镜像入口」。
type epDocker struct{ *fakeDocker }

func (epDocker) ImageEntrypoint(context.Context, string) ([]string, error) {
	return []string{"/init", "androidboot.hardware=redroid"}, nil
}

func TestStartWrapsEntrypointWithInitHelper(t *testing.T) {
	svc, fd, _ := newTestService(t, true, "software")
	svc.docker = epDocker{fd}
	// 启动器现在拷成 /data 里的普通文件（不再 bind），所以 InitHelper 得是个真文件
	launcher := filepath.Join(t.TempDir(), "prism-phone-agent")
	if err := os.WriteFile(launcher, []byte("#!launcher\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc.cfg.InitHelper = launcher
	svc.cfg.Timens = true // 开着 timens：入口不带 --no-timens
	p, _ := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	if err := svc.Start(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	spec := fd.created["pp-"+p.ID]
	// 开机时长不再写死 0，而是「现在-创建时间」（新机约 1 秒起，踩坑 #178）；只校验结构 + 那位是正整数。
	ep := spec.Entrypoint
	if len(ep) != 5 || ep[0] != "/data/.ppi" || ep[1] != "pp-init" || ep[3] != "/init" || ep[4] != "androidboot.hardware=redroid" {
		t.Fatalf("入口不对：%v", ep)
	}
	if n, err := strconv.Atoi(ep[2]); err != nil || n < 1 {
		t.Fatalf("开机时长秒数不对（该是正整数）：%v", ep)
	}
	// 多开 binder：第一台拿 slot 0 = binder 1/2/3，docker bind 进容器。
	if spec.Labels["prism-phone.binder"] != "0" {
		t.Fatalf("binder 槽位标签不对：%v", spec.Labels)
	}
	bindsStr := strings.Join(spec.Binds, " ")
	for _, b := range []string{"/dev/binder1:/dev/binder", "/dev/binder2:/dev/hwbinder", "/dev/binder3:/dev/vndbinder"} {
		if !strings.Contains(bindsStr, b) {
			t.Fatalf("缺 binder bind %s：%v", b, spec.Binds)
		}
	}
	if spec.Labels["prism-phone.shutdown"] != "init" {
		t.Fatal("缺容器关机隔离标记")
	}
	// 启动器不再是 bind，而是拷进 dataDir 的普通文件
	if strings.Contains(strings.Join(spec.Binds, " "), ":/data/.ppi") {
		t.Fatalf("启动器不该再用 bind：%v", spec.Binds)
	}
	got, err := os.ReadFile(filepath.Join(svc.dataDir(p.ID), ".ppi"))
	if err != nil || string(got) != "#!launcher\n" {
		t.Fatalf("启动器没拷成 dataDir/.ppi 普通文件：%v %q", err, string(got))
	}
}

func TestNoInitHelperKeepsImageEntrypoint(t *testing.T) {
	svc, fd, _ := newTestService(t, true, "software")
	svc.docker = epDocker{fd}
	p, _ := svc.Create(CreateRequest{Name: "A", ModelID: "poco-x4-gt", AndroidVersion: 14, ProxyID: DirectDevProxyID})
	_ = svc.Start(context.Background(), p.ID)
	if spec := fd.created["pp-"+p.ID]; spec.Entrypoint != nil {
		t.Fatalf("没配启动器时不该改入口：%v", spec.Entrypoint)
	}
}

func TestPhoneCommandFallsBackToDockerExec(t *testing.T) {
	svc, id := startForResume(t)
	// 没开时间命名空间：docker exec
	if c := svc.phoneCommand(context.Background(), id, "screenrecord"); !strings.HasSuffix(c.Path, "docker") || c.Args[1] != "exec" {
		t.Fatalf("应该用 docker exec：%v", c.Args)
	}
	// 开了，但拿不到容器进程号（假 Docker 的 Pid 是 0）：也退回 docker exec，不会拼出坏命令
	svc.cfg.InitHelper = "/x"
	if c := svc.phoneCommand(context.Background(), id, "screenrecord"); c.Args[1] != "exec" {
		t.Fatalf("拿不到 Pid 时应退回 docker exec：%v", c.Args)
	}
}
