# Q1 安卓 15 商店版预装更新

本次发布将 Google Play 商店从 41.9.17-31 升至 55.1.11-34，将 Google Play 服务从 24.28.35 升至 26.49.34。适用于同一镜像上的所有机型档案。安卓 16、无商店镜像、管家、客户端均保持原版本。更新管家不会自动替换安卓镜像。

| 用途 | Docker 镜像 ID |
| --- | --- |
| 受支持的旧底包 | `sha256:1ea5f1be6501b36b700ed9c8d65703bbac61a73781a23bd7ad759ce106b8879d` |
| Q1 三机实测镜像 | `sha256:3004e024a355815d554350324a820ad14b5ba3071cc09551fc1ede7a8c5b9725` |

## 选用哪种部署方式

- 已部署的 Q1 只需运行 `python3 play15.py verify`。命令在临时容器内校验文件，不启动安卓，不访问手机数据。
- 新板沿用仓库 `host/board/export-dist.sh` 和 `host/board/bootstrap.sh` 的整机离线迁移流程。在已更新的源板重新导出，导入并恢复 SELinux 标签后再校验。
- 已有表中旧底包的同款板可以按下文仅更新两个系统应用。需要具备使用授权的源镜像。GitHub 发布包提供工具、摘要和测试，不含 Google 二进制、用户数据或完整镜像。

## 离线构建

在 Q1 同环境的 ARM64 Alpine 上以 root 运行，使用 Python 3.11 以上版本、Docker overlay2、`/mmc/overlay2` 和 `/mmc/pp-build`。在本目录执行命令。仅使用可信的本地 Docker 主机和管理员独占的输入目录。

1. 在具有实测镜像的源板执行以下命令。目标目录必须尚不存在。通过受控离线方式将整个目录复制到目标板同一路径，保持内容和目录层次。

```sh
python3 play15.py export /mmc/pp-build/play15-files
```

2. 目标板先确认具备指定旧底包，再构建候选镜像。程序检查 19 个签名 APK 和 20 个 ART 文件的 SHA-256，包括同版本地图分包。文件来自已验证的系统目录，不能混用其他 Android 版本或重新生成的缓存。程序在隔离的写时复制容器内操作，只标记新增层，用挂载视图复核文件、权限和 SELinux 标签。构建结果 ID 因层结构和时间不同而变化，命令输出 `candidate` 标签，不切换正式标签。

```sh
python3 play15.py build /mmc/pp-build/play15-files
```

3. 在维护窗口记录候选标签，在隔离测试板验收。确认后执行下列命令，先备份原标签。请将 `CANDIDATE` 设置为上一步输出的完整候选标签。操作期间暂停其他镜像发布及新建、启动任务。切换对下次冷启动生效。

```sh
set -eu
: "${CANDIDATE:?请填写完整候选标签}"
tag=prism-redroid-mali:15-gms-wifi-tel-apps
old=sha256:1ea5f1be6501b36b700ed9c8d65703bbac61a73781a23bd7ad759ce106b8879d
backup="$tag-preplay-20261219"
id() { docker image inspect -f '{{.Id}}' "$1"; }
new=$(id "$CANDIDATE")
python3 play15.py verify --image "$new"
test "$(id "$tag")" = "$old"
if docker image inspect "$backup" >/dev/null 2>&1; then
  test "$(id "$backup")" = "$old"
else
  docker tag "$old" "$backup"
fi
docker tag "$new" "$tag"
test "$(id "$tag")" = "$new"
```

回退前核对备份 ID 与表中旧底包完全一致，再执行 `docker tag prism-redroid-mali:15-gms-wifi-tel-apps-preplay-20261219 prism-redroid-mali:15-gms-wifi-tel-apps`。回退不清理已有用户分区里的应用更新。

## 验收记录

旧版在首次联网后更新 Google 服务期间出现过包冻结和 Chrome 退出。第一版候选在并发启动时出现广播超时和线程阻塞，第二版加入预编译文件后又有一台按需补装地图模块。最终版同时预装地图分包，保留系统安全检查和自动更新。

最终版在 Q1 上并发新建三台安卓 15 商店机，每台约 4 GB 内存，使用两种机型档案。均成功联网、完成初始化并打开商店登录页。Chrome 空白页分别观察 490、494、491 秒，每台 47 次主进程采样及 27 次前台窗口抽查均通过。未见前台退出、包替换、冻结、崩溃或应用无响应。后台身份凭据模块各重载一次并恢复。未测账号登录、下载、支付或后续新版本推送。离线重建候选另做了 39 个文件的内容和系统元数据校验。

运行 `python3 -m unittest -v` 可复查离线工具的六项测试。
