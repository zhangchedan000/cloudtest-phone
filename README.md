# 云测机 · ARM 安卓云手机（自有开发测试）

在 ARM 机器上用容器跑多台安卓（Redroid），每台有独立的机型档案和独立代理，用网页统一管理。以后作为用户已有 Prism 系统的一个页面接入。

## 项目定位

本仓库用于在**自有或经过授权的私有测试环境**中研发 ARM 安卓云手机系统。开发重点是 Redroid 容器、安卓多实例、设备配置档案与硬件兼容性、独立网络、远程操作、后台管理、运行稳定性和自动化测试。技术架构、已实现功能与开发路线保持不变。

**系统信息处理的当前实现**：部分实验模块根据设备档案生成 `/proc`、`/sys` 的替代文件内容，并通过 bind mount 调整安卓容器中的读取视图；这不同于修改 Linux 内核。真正的内核及驱动修改属于后续硬件适配阶段。现有实验代码、历史命名与实际测试记录均保留。

后续工作按具体功能开展：优先推进容器管理、版本管理、系统兼容、独立网络、远程操作和后台管理。系统属性、内核接口与文件视图的测试应在自有或授权的隔离环境内进行，记录实施方式、兼容性、稳定性与回滚方案。涉及第三方应用身份识别或安全机制的具体实现需要单独评估；不要因此暂停其他正常开发，也不要将仅有代码的功能视为已通过实机验证。

**研发验收原则**：优先通过系统诊断工具、自编测试程序与容器日志验证各项功能；保留真实系统行为和既有技术历史，不以第三方平台误判设备类型作为验收指标。

> 接手前先读 [`CLAUDE.md`](CLAUDE.md)，再按顺序读 [`docs/进度记录.md`](docs/进度记录.md)、[`docs/踩坑记录.md`](docs/踩坑记录.md)、[`docs/架构.md`](docs/架构.md)、`git log`。

## 目录

| 目录 | 是什么 | 换硬件要不要改 |
|---|---|---|
| `agent/` | 宿主机管家程序（Go）：开关安卓、改参数、管代理、传画面，同时提供网页 | 不改 |
| `web/` | 管理页（React 19 + Ant Design 6，和 Prism 同一套） | 不改 |
| `profiles/` | 机型库（真实机型的参数档案） | 换显卡要换一批机型 |
| `host/` | 宿主机安装脚本、环境自检、安卓镜像构建脚本 | 不改 |
| `host/board/` | **板子（魔云腾 Q1，Alpine + OpenRC）的系统配置 + 一键安装 / 更新脚本 `install.sh`** | 换板子照着改 |
| `tools/dist/` | 给板子用的管家安装包（ARM64，`agent/build-dist.sh` 打包，带 sha256） | — |
| `docs/` | 方案、进度记录、踩坑记录 | — |

## 开关机动画

优先使用机型包中的原厂动画。新版 `host/models/collect-model.py` 会从已授权的真机上读取公开的标准 Android 动画。也可以把 `model.json` 和 `media/` 放在同一个 ZIP 的根目录，通过现有机型导入入口上传。支持以下文件，每个不超过 64 MiB。

- `media/bootanimation.zip` 用于开机。
- `media/bootanimation-dark.zip` 用于 Android 深色开机，缺少普通版时也用作普通版。
- `media/shutdownanimation.zip` 用于关机。

机型包内的动画 ZIP 保留原件，须使用 Android 标准的 Store 方式保存 `desc.txt` 和 PNG 或 JPEG 帧。支持多段、重复播放、暂停和 `trim.txt`。暂不支持 QMG 等厂商私有格式。投屏只播放画面，不播放 ZIP 内的音频。

重新导入同一机型的参数时保留已有原件。其他档案仅在品牌和硬件型号都匹配且资源唯一时复用。开机和关机分别匹配，缺少文件或校验失败的部分使用按品牌和型号生成的备用动画。

需要自定义备用动画时，可以在机型 JSON 的 `values.powerAnimation` 或顶层 `powerAnimation` 里指定。采集包使用 `device_info.json` 的顶层 `powerAnimation`。以下是该字段的值。

```json
{
  "boot": { "style": "orbit", "color": "#FF8847" },
  "shutdown": { "style": "bloom", "color": "#77CFFF" }
}
```

样式支持 `orbit`、`bloom`、`wave`，颜色使用 `#RRGGBB`。缺失或无效项按机型补齐。管理端从手机列表读取解析结果，Android 在下次开机时挂载选中的只读动画包。投屏在视频流中断时继续显示过渡，直到新画面到达或操作结束。Android 是否播放原生关机动画取决于镜像和关机路径。

## 机器

| 机器 | 用途 |
|---|---|
| 魔云腾 Q1（RK3588，DC 设备 `mytos-pro-q1`） | **正式运行环境**：Mali-G610 硬件加速，安卓 13/14/15/16 |
| 甲骨文阿什本 ARM（`instance-20260727-1515`） | 原开发测试机，**2026-11-21 起停用**（开发阶段结束，自动同步已关） |
| 甲骨文新加坡 ARM（`instance-20260730-1622`） | 跑现有业务（Prism 团队服务等），**不动**；只额外放了「AI 控制入口」`ai.orenge.ccwu.cc`（2026-12-04 用户同意，见下面「AI 控制」） |

## AI 控制（MCP）

让 AI（Claude 等支持 MCP 的程序）直接操作云手机：看有哪些手机、开关机、截图、读屏幕上的文字和按钮、点、滑、打字、按键、看 / 打开应用。代码 `agent/internal/api/mcp.go`（入口）、`agent/internal/phones/uidump.go`（读屏幕元素）。

- **管理页「API」页（左边栏「代理」下面）**：给使用者用的入口——两种连法的地址（一键复制）、外网入口开关和通不通检测、钥匙（显示 / 复制 / 换新）、照着填的 Claude 网页版 / Claude Code / 其它软件配置、AI 最近操作记录、「允许 AI 控制」总开关。后端 `agent/internal/api/aisettings.go`，页面 `web/src/pages/other/AIPage.tsx`。页面里换过的钥匙和开关存在 `数据目录/ai-settings.json`，比下面的 `PP_AI_TOKEN` 优先。
- **AI 专用口令**：板子 `/etc/conf.d/prism-phone-agent` 里的 `PP_AI_TOKEN`（至少 16 位、不能和管理口令一样）。这个口令**只能用 /mcp**，不能开管理页、不能删手机 / 重置 / 改代理 / 升级。管理口令也能用 /mcp。查看口令：板子上 `grep PP_AI_TOKEN /etc/conf.d/prism-phone-agent`。
- **地址**（二选一）：
  - 外网（云端 AI）：`https://ai.orenge.ccwu.cc/mcp`。新加坡服务器只放行 `/mcp`，别的路径一律 404；板子用 SSH 反向隧道连过去（服务 `prism-phone-ai-tunnel`）。
  - 局域网（本地 AI）：`http://192.168.68.194:8099/mcp`。
- **口令怎么带**：请求头 `Authorization: Bearer <AI口令>`；客户端不支持自定义请求头时，把口令放进网址：`https://ai.orenge.ccwu.cc/mcp/<AI口令>`（这个网址就等于口令，别外传）。
- **配置示例**：Claude Code：`claude mcp add --transport http yuncs https://ai.orenge.ccwu.cc/mcp --header "Authorization: Bearer <AI口令>"`；Claude 网页 / 桌面版「连接器 → 添加自定义连接器」填 `https://ai.orenge.ccwu.cc/mcp/<AI口令>`；其它客户端（JSON 配置）：
  ```json
  { "mcpServers": { "yuncs": { "type": "http", "url": "https://ai.orenge.ccwu.cc/mcp", "headers": { "Authorization": "Bearer <AI口令>" } } } }
  ```
- **坐标**：AI 看到的截图宽度不超过 720，点击坐标就按截图算，管家自动换算成手机真实像素。
- **记录**：AI 每次操作都记在板子 `/mmc/pp-data/ai-actions.log`（时间、来源 IP、工具、参数、成败；打的字只记前 50 个字），超过 5MB 自动轮换。
- **防乱试**：同一个 IP 10 分钟内口令错 20 次就暂时拒绝；同时最多 8 个操作在跑。
- **新加坡那边的设置**：`host/singapore/setup-ai-tunnel.sh`（用户 pptunnel 只能开那一个转发、NPM 手写配置、证书每天自动续期；文件末尾有撤销步骤）。板子这边：`host/board/etc/init.d/prism-phone-ai-tunnel` + `/etc/conf.d/prism-phone-ai-tunnel`（模板 `.example` 里有一次性准备步骤）。
- **关掉外网入口 / 换口令**：在「API」页点就行（关外网 = 板子 `rc-service prism-phone-ai-tunnel stop` + `rc-update del`，开机也不自动连）。外网地址取 `/etc/conf.d/prism-phone-ai-tunnel` 里的 `PP_AI_PUBLIC_URL`。

## 部署

### 板子（魔云腾 Q1 / Alpine，正式环境）

**安卓 15 带商店版** 的 Google Play 商店 55.1.11-34 和服务 26.49.34 随安卓镜像部署。已用新版镜像的板子无需重复操作。详见 [镜像校验、离线更新和回退](host/image/q1-play15/README.md)。

**新板子第一次装**：老板子上 `host/board/export-dist.sh` 打包复用件到 `/mmc/pp-dist` → 拷到新板 → 新板上 `sh bootstrap.sh`（[`docs/上板流程.md`](docs/上板流程.md) 开头「换新板快速流程」）。

**日常更新 / 体检**：板子上 root 执行（不用 clone 仓库）：

```sh
wget -qO /tmp/pp-install.sh https://raw.githubusercontent.com/zhangchedan000/cloudtest-phone/main/host/board/install.sh
sh /tmp/pp-install.sh            # 装 / 更新到 GitHub main 最新（只换有变化的文件、只重启受影响的服务，起不来自动回滚）
sh /tmp/pp-install.sh --check    # 只体检：软件包、网络规则、服务、风扇、端口、令牌文件、根分区
```

令牌和启动参数在板子 `/etc/conf.d/prism-phone-agent`（权限 600），模板见 `host/board/etc/conf.d/prism-phone-agent.example`。发新版：提交代码 → `bash agent/build-dist.sh` → `git add -f tools/dist/prism-phone-agent-arm64.gz*` 提交推送 → 板子跑上面的 install.sh。

**升级包签名（可选，用户决定当前不启用，见进度记录「用户的决定」）**：不启用时升级只核 SHA256。启用后只有持有私钥的人打的包才能装（网页「在线升级」和 install.sh 都会验）。步骤留在这里备查：

1. 在**自己电脑**（打包的那台）上生成钥匙，私钥只放这台电脑、别提交、别发给任何人，丢了就只能重新生成并重装所有板子：
   ```bash
   mkdir -p ~/.prism-phone && cd agent && go run ./tools/ppsign keygen ~/.prism-phone/update-sign.key > internal/selfupdate/update-signing.pub
   ```
2. 提交 `agent/internal/selfupdate/update-signing.pub`（公钥，可以公开），照常 `bash agent/build-dist.sh` 打包（会自动签出 `.sig`）、提交推送、板子跑 install.sh。
3. 从这一版起，板子上的管家只认带正确签名的升级包；之后每次打包都要在有私钥的电脑上做（没私钥 build-dist.sh 会拒绝出包）。

### Ubuntu 服务器（原阿什本开发机的方式，systemd）

```bash
git clone https://github.com/zhangchedan000/cloudtest-phone /opt/prism-phone/repo && cd /opt/prism-phone/repo
bash host/setup-host.sh                      # 第一次：Docker、binderfs 等
bash host/install-agent.sh --no-pull         # 编译并安装管家程序（systemd 服务 prism-phone-agent）
bash host/itest-api.sh                       # 实机测试，逐项打勾
```

- 更新：**以 GitHub 为准**。`bash host/auto-update.sh install` 之后服务器每天北京时间 4 点自动跟 GitHub 同步并更新管家程序；手动立即同步：`bash host/auto-update.sh run`（新程序起不来会自动换回旧的）。⚠ 自动同步不验签名：GitHub 账号泄露 = 服务器被以 root 执行任意代码，不用时 `bash host/auto-update.sh remove` 关掉
- 参数：`/etc/prism-phone/agent.env`；管理页默认只监听本机，在自己电脑上 `ssh -L 8099:127.0.0.1:8099 服务器` 后打开 http://127.0.0.1:8099
- 用域名打开（阿什本当时配的 `https://phone.peachshop.cyou`）：Nginx Proxy Manager 反代到 127.0.0.1:8099，并且**必须**设 `PP_TOKEN`（反代后所有请求都像来自本机，不设口令谁都能控制手机）；NPM 那条代理的「高级」里要加 `proxy_buffering off; proxy_request_buffering off; proxy_read_timeout 600s; proxy_send_timeout 600s; client_max_body_size 2g;`（踩坑 #29）
- 网络模块（每台手机走自己的代理）：`bash host/network.sh install` → 管家程序参数加 `-mihomo-api 127.0.0.1:9090` → `bash host/network.sh apply`（3 分钟内不 `confirm` 自动撤销）
