#!/usr/bin/env python3
"""导入机型包 → 机型档案（加进本地机型库，管家重启后就能选；和魔云腾「导入本地机型」一个意思）。

支持两种包：
  - 我们自己的采集包（host/models/collect-model.py 录的 zip）
  - 魔云腾机型包（外层 zip 里套一个机型 zip + cfg.json；新旧几种格式都认）

用法（板子上，root）：
  python3 -I host/models/import-model.py <包.zip> [<包.zip> ...] [--out /mmc/pp-data/models] [--tac <tac_by_model.json>]
           [--host-gpu Mali-G610] [--host-cpus 8] [--dry-run]
产物：<out>/models/<id>.json（机型档案）、<out>/cpu/<id>.json（真机 CPU 目录模板，有采到才有）

分档（tier）：
  consistent  真机显卡就是板子的显卡（Mali-G610）：显卡、编解码「干活」一面天然一致
  disguised   显卡不一样：只能靠伪装，查 Vulkan / 性能 / 渲染指纹会露馅（面板会提示）
CPU 和板子不是同一代（ARMv9 核心）的，标 cpuMismatch。
"""
import base64, hashlib, io, json, os, re, sys, tempfile, zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(HERE))
KEEP = [  # 和 host/extract-buildprops.py 一样：只留身份字段
    re.compile(r"^ro\.((system|vendor|odm|product|system_ext|vendor_dlkm|odm_dlkm|system_dlkm|bootimage)\.)?build\.(fingerprint|id|tags|type|version\.incremental|date\.utc)$"),
    re.compile(r"^ro\.product\.((system|vendor|odm|product|system_ext|vendor_dlkm|odm_dlkm|system_dlkm)\.)?(brand|device|manufacturer|model|name|marketname)$"),
    re.compile(r"^ro\.build\.(display\.id|flavor|product|host|user|description)$"),
]
# ARMv9 的核（RK3588 是 A76 / A55，指令集对不上）：A510 0xd46、A710 0xd47、A715 0xd4d、A720 0xd81、A520 0xd80、X2 0xd48、X3 0xd4e、X4 0xd82
ARMV9_PARTS = {0xd46, 0xd47, 0xd4d, 0xd81, 0xd80, 0xd48, 0xd4e, 0xd82, 0xd87, 0xd85}
PART_NAMES = {0xd05: "Cortex-A55", 0xd0b: "Cortex-A76", 0xd0d: "Cortex-A77", 0xd41: "Cortex-A78", 0xd44: "Cortex-X1", 0xd46: "Cortex-A510",
              0xd47: "Cortex-A710", 0xd48: "Cortex-X2", 0xd4d: "Cortex-A715", 0xd4e: "Cortex-X3", 0xd80: "Cortex-A520", 0xd81: "Cortex-A720", 0xd82: "Cortex-X4"}
LINK_NAMES = {"cpufreq", "of_node", "subsystem", "driver", "firmware_node", "device", "port"}
SYS_CPU = "/sys/devices/system/cpu"
# 个别机型的采集包 densityDpi 不可信（采集时开了「放大显示」，如三星 S24 录成 600=288dp，真机出厂是 450=384dp）：用出厂默认兜底
DPI_FALLBACK = {"samsung-sm-s921b": 450}


def parse_props(text):
    props = {}
    for line in text.splitlines():
        line = line.strip()
        m = re.match(r"^\[(.+?)\]: \[(.*)\]$", line)            # getprop 格式
        if m:
            props[m.group(1)] = m.group(2); continue
        if "=" in line and not line.startswith("#"):
            k, v = line.split("=", 1); props[k.strip()] = v.strip()
    return props


POWER_NAMES = ("bootanimation.zip", "bootanimation-dark.zip", "shutdownanimation.zip")
POWER_DIRS = ("apex/com.android.bootanimation/etc/", "product/media/", "system/product/media/",
              "oem/media/", "system/media/", "vendor/media/", "media/", "")


class Pkg:
    """把包里的文件读成 {相对路径: bytes}，链接 {相对路径: 目标}（魔云腾的包剥掉外层和机型目录前缀）。"""
    def __init__(self, path):
        self.files, self.links, self.kind, self.cfg, self.model_json = {}, {}, "", {}, None
        # 兜底导入（冗余）：不是 zip 包、而是单个文件时，尽量认出来；缺的字段后面 convert 按板子默认补。
        ext = path.lower().rsplit(".", 1)[-1] if ("." in os.path.basename(path) and os.path.isfile(path)) else ""
        if ext == "json":
            with open(path, "rb") as src:
                raw = src.read()
            try:
                j = json.loads(raw.decode("utf-8", "replace"))
            except Exception:
                j = None
            # 已经是我们的机型档（有 values / gpuFamily）→ 直接存，不用再解析
            if isinstance(j, dict) and ("values" in j or "gpuFamily" in j):
                self.kind = "model-json"; self.model_json = j; return
            # 否则当成魔云腾 device_info.json（convert 大量读它）
            self.kind = "loose"; self.files["device_info.json"] = raw; return
        if ext in ("prop", "properties", "txt", "getprop", "log"):   # build.prop / getprop 转储
            self.kind = "loose"; self.files["props.txt"] = open(path, "rb").read(); return
        if os.path.isdir(path):                       # 已经解开的目录（例如板子上 /mmc/phoneModel/<包>/<型号>）
            self.kind = "ours" if os.path.exists(os.path.join(path, "meta.json")) else "mytos"
            cfg = os.path.join(os.path.dirname(path.rstrip("/")), "cfg.json")
            if os.path.exists(cfg):
                self.cfg = json.load(open(cfg))
            for root, dirs, files in os.walk(path):
                for n in dirs + files:
                    full = os.path.join(root, n); rel = os.path.relpath(full, path).replace(os.sep, "/")
                    if os.path.islink(full):
                        self.links[rel] = os.readlink(full)
                    elif os.path.isfile(full):
                        self.files[rel] = open(full, "rb").read()
            return
        z = zipfile.ZipFile(path)
        names = z.namelist()
        inner = [n for n in names if n.endswith(".zip") and os.path.basename(n) not in POWER_NAMES]
        if "model.json" in names and "meta.json" not in names:
            self.kind = "model-json"
            self._load(z, "", power_only=True)
            if z.getinfo("model.json").file_size > 16 << 20:
                raise ValueError("model.json 过大")
            self.model_json = json.loads(z.read("model.json"))
            if not isinstance(self.model_json, dict):
                raise ValueError("model.json 应为对象")
        elif "meta.json" in names or "props.txt" in names or "device_info.json" in names:
            self.kind = "ours"; self._load(z, "")
        elif inner:
            self.kind = "mytos"
            if "cfg.json" in names:
                self.cfg = json.loads(z.read("cfg.json"))
            iz = zipfile.ZipFile(io.BytesIO(z.read(inner[0])))
            # 有的包里面还有一层机型同名目录（PJA110/…）
            tops = {n.split("/")[0] for n in iz.namelist()}
            prefix = ""
            if len(tops) == 1 and not any(n == next(iter(tops)) for n in iz.namelist()):
                prefix = next(iter(tops)) + "/"
            self._load(iz, prefix)
            self._load(z, "", power_only=True)
        else:
            raise SystemExit(f"{path}：认不出是什么机型包")

    def _load(self, z, prefix, power_only=False):
        for info in z.infolist():
            n = info.filename
            if not n.startswith(prefix) or n.endswith("/"):
                continue
            rel = n[len(prefix):]
            if power_only and (os.path.basename(rel) not in POWER_NAMES or rel in self.files):
                continue
            if os.path.basename(rel) in POWER_NAMES and info.file_size > 64 << 20:
                print(f"⚠ {os.path.basename(rel)} 超过 64 MiB，跳过动画")
                continue
            data = z.read(info)
            if (info.external_attr >> 16) & 0o170000 == 0o120000:
                self.links[rel] = data.decode(); continue
            self.files[rel] = data

    def text(self, name):
        b = self.files.get(name)
        return b.decode("utf-8", "replace") if b is not None else ""


def cpu_tree(pkg):
    files, links, dirs = {}, {}, set()
    for rel, data in pkg.files.items():
        if not rel.startswith("cpu/"):
            continue
        p = rel[4:]
        try:
            s = data.decode("utf-8")
        except UnicodeDecodeError:
            continue
        base = p.split("/")[-1]
        st = s.strip()
        if base in LINK_NAMES and st and "\n" not in st and (st.startswith("../") or st.startswith("/")):
            parent = SYS_CPU + ("/" + os.path.dirname(p) if os.path.dirname(p) else "")
            target = os.path.normpath(os.path.join(parent, st))
            links[p] = os.path.relpath(target, parent) if target == SYS_CPU or target.startswith(SYS_CPU + "/") else st
            continue
        files[p] = s
    for rel, tgt in pkg.links.items():
        if rel.startswith("cpu/"):
            links[rel[4:]] = normalize_cpu_link(rel[4:], tgt)
    if not any(re.match(r"^cpu\d+/regs/identification/midr_el1$", p) for p in files):
        return None
    return {"files": files, "links": links, "dirs": sorted(dirs)}


def normalize_cpu_link(rel, target):
    """把采集到的符号链接目标还原成真机 sysfs 的样子。
    有的魔云腾包把 cpuN/cpufreq、of_node、subsystem 等存成**真符号链接**，目标是解包时的临时
    提取路径（/data/app/.../task_xxx/...）——照搬进树会让 App `readlink` 到提取路径，大破绽。
    这里按锚点把它还原：cpufreq 指回本树的 policy（和现有树一样的相对写法），其余还原到 /sys。"""
    t = (target or "").replace("\\", "/").strip()
    base = rel.split("/")[-1]
    if not t or t.startswith("../") or t.startswith("/sys/"):
        return t                                   # 已经是规整的
    if base == "cpufreq":
        m = re.search(r"/cpufreq/(policy\d+)", t)
        if m:
            return "..//cpu/cpufreq/" + m.group(1)  # 对齐现有树（honor 等）的写法
    for anchor, pre in (("/firmware/", "/sys"), ("/platform/", "/sys/devices"),
                        ("/bus/", "/sys"), ("/devices/", "/sys")):
        i = t.find(anchor)
        if i >= 0:
            return pre + t[i:]
    return t


def fit_tree_to_host(tree, host):
    """采集核数 > 板子核数（host）时，把 CPU 目录模板缩到 host 个核、重编号成 0..host-1（踩坑 #147）。
    魔云腾内核要求模板核数 == 板子物理核数，否则把 /sys/.../cpu 下路径按目录接管、整棵树挂不上
    （这正是 Tensor G3 / Exynos 这类 9、10 核机型之前没有 CPU 树、midr 伪装不了的根因）。
    缩核规则：只要核数 > host，就从「保留核最多的频率组」（并列取最高频最低的）里删掉编号最大的核，
    每个频率组至少留 1 个（保住大/中/小核结构）；然后把所有核号、policy 名、CPU 列表 / 位掩码、
    cpufreq 链接目标一并改好。只做缩核（host 以内原样返回）。"""
    files, links, dirs = tree["files"], tree["links"], tree.get("dirs", [])
    cpus = sorted({int(m.group(1)) for p in files for m in [re.match(r"cpu(\d+)(?:/|$)", p)] if m})
    if len(cpus) <= host:
        return tree
    policies = {}                                   # policy 名 -> 该组的核集合
    for p, v in files.items():
        m = re.match(r"cpufreq/(policy\d+)/related_cpus$", p)
        if m:
            policies[m.group(1)] = {int(x) for x in v.split()}
    if not policies:
        policies = {"policy0": set(cpus)}            # 没频率组信息：整组当一簇兜底
    pol_max = {}
    for pol in policies:
        mf = files.get(f"cpufreq/{pol}/cpuinfo_max_freq", "").strip()
        pol_max[pol] = int(mf) if mf.isdigit() else 0
    pol_of = {c: pol for pol, cs in policies.items() for c in cs}
    keep = set(cpus)
    while len(keep) > host:
        groups = {}
        for c in keep:
            groups.setdefault(pol_of.get(c), []).append(c)
        cand = [(pol, cs) for pol, cs in groups.items() if pol is not None and len(cs) > 1]
        if not cand:
            break
        cand.sort(key=lambda kv: (-len(kv[1]), pol_max.get(kv[0], 0)))
        keep.discard(max(cand[0][1]))               # 删这组里编号最大的核
    keep = sorted(keep)
    remap = {old: new for new, old in enumerate(keep)}       # 旧核号 -> 新核号（连续 0..host-1）
    pol_rename = {}                                          # 旧 policy 名 -> 新名（按组内最小新核号）
    for pol, cs in policies.items():
        kept = sorted(remap[c] for c in cs if c in remap)
        if kept:
            pol_rename[pol] = f"policy{kept[0]}"

    SENT = "\x00"

    def ren_path(p):
        p2 = re.sub(r"^cpu(\d+)(?=/|$)",
                    lambda m: f"cpu{remap[int(m.group(1))]}" if int(m.group(1)) in remap else SENT, p)
        if SENT in p2:
            return None                             # 被删核的条目：丢掉
        return re.sub(r"cpufreq/(policy\d+)",
                      lambda m: "cpufreq/" + pol_rename.get(m.group(1), m.group(1)), p2)

    def ren_list(s):
        spaced = " " in s.strip()
        got = []
        for tok in s.replace(",", " ").split():
            if "-" in tok:
                a, b = tok.split("-"); rng = range(int(a), int(b) + 1)
            else:
                rng = [int(tok)]
            got += [remap[c] for c in rng if c in remap]
        got = sorted(set(got))
        if not got:
            return ""
        if spaced:
            return " ".join(str(c) for c in got)
        out, i = [], 0
        while i < len(got):
            j = i
            while j + 1 < len(got) and got[j + 1] == got[j] + 1:
                j += 1
            out.append(str(got[i]) if i == j else f"{got[i]}-{got[j]}")
            i = j + 1
        return ",".join(out)

    def ren_mask(s):
        groups = s.split(",")
        if not all(re.fullmatch(r"[0-9a-fA-F]+", g.strip() or "") for g in groups):
            return s
        bits = 0
        for g in groups:
            bits = (bits << 32) | int(g.strip(), 16)
        nb = 0
        for old, new in remap.items():
            if (bits >> old) & 1:
                nb |= 1 << new
        if len(groups) > 1:
            hx = f"{nb:0{len(groups) * 8}x}"[-len(groups) * 8:]
            return ",".join(hx[i:i + 8] for i in range(0, len(hx), 8))
        return f"{nb:0{max(1, (host + 3) // 4)}x}"   # 位宽按板子核数（8 核 -> 2 位，和真机 8 核树一致）

    LIST_BASES = {"online", "present", "possible", "offline", "isolated", "related_cpus", "affected_cpus"}
    MASK_BASES = {"package_cpus", "core_cpus", "core_siblings", "thread_siblings", "die_cpus", "cluster_cpus"}

    def nl_suffix(v):
        return "\n" if v.endswith("\n") else ""

    nf = {}
    for p, v in files.items():
        np_ = ren_path(p)
        if np_ is None:
            continue
        base = p.split("/")[-1]
        if base in LIST_BASES or base.endswith("_list"):
            v = ren_list(v.strip()) + nl_suffix(v)
        elif base in MASK_BASES or base.endswith("_map"):
            v = ren_mask(v.strip()) + nl_suffix(v)
        nf[np_] = v
    nl = {}
    for p, tgt in links.items():
        np_ = ren_path(p)
        if np_ is None:
            continue
        base = p.split("/")[-1]
        if base == "cpufreq":
            m = re.search(r"(policy\d+)", tgt)
            if m:
                tgt = "..//cpu/cpufreq/" + pol_rename.get(m.group(1), m.group(1))
        elif base == "of_node":
            mi = re.match(r"cpu(\d+)/of_node$", np_)
            if mi:
                tgt = f"/sys/firmware/devicetree/base/cpus/cpu@{int(mi.group(1)) * 0x100:x}"
        nl[np_] = tgt
    nd = sorted(x for x in (ren_path(d) for d in dirs) if x is not None)
    tree["files"], tree["links"], tree["dirs"] = nf, nl, nd
    return tree


def cpu_parts_from(tree, cpuinfo):
    midrs = []
    if tree:
        i = 0
        while f"cpu{i}/regs/identification/midr_el1" in tree["files"]:
            midrs.append(int(tree["files"][f"cpu{i}/regs/identification/midr_el1"].strip(), 16)); i += 1
    if not midrs:   # 没有 CPU 目录：从 cpuinfo 拼
        cur = {}
        for line in cpuinfo.splitlines() + [""]:
            if not line.strip():
                if "CPU part" in cur:
                    midrs.append((int(cur.get("CPU implementer", "0x41"), 16) << 24) | (int(cur.get("CPU variant", "0"), 16) << 20)
                                 | (0xf << 16) | (int(cur["CPU part"], 16) << 4) | int(cur.get("CPU revision", "0")))
                cur = {}; continue
            k, _, v = line.partition(":"); cur[k.strip()] = v.strip()
    parts = []
    for m in midrs:
        part = (m >> 4) & 0xfff
        s = f"0x{m:08x}"
        if parts and parts[-1]["midr"] == s:
            parts[-1]["count"] += 1
        else:
            parts.append({"part": PART_NAMES.get(part, f"0x{part:03x}"), "midr": s, "count": 1})
    return parts, midrs


def max_freqs(tree, n):
    out = []
    for i in range(n):
        v = (tree or {}).get("files", {}).get(f"cpu{i}/cpufreq/cpuinfo_max_freq", "")
        if not v:
            link = (tree or {}).get("links", {}).get(f"cpu{i}/cpufreq", "")
            if link:
                v = tree["files"].get(os.path.normpath(os.path.join(f"cpu{i}", link, "cpuinfo_max_freq")), "")
        if v.strip().isdigit():
            out.append(int(v.strip()))
    return out if len(out) == n else None


def gpu_of(pkg, props):
    di = pkg.text("device_info.json")
    m = re.search(r'"(?:gles20\.renderer|glRenderer)"\s*:\s*"([^"]+)"', di)
    if m:
        return m.group(1)
    m = re.search(r"GLES: [^,]+, ([^,]+),", pkg.text("gpu/surfaceflinger.txt"))
    if m:
        return m.group(1).strip()
    m = re.search(r"(Mali-[A-Z0-9 -]+|Adreno \(TM\) \d+|Xclipse \d+)", pkg.text("adb_debug.prop") + pkg.text("props.txt"))
    return m.group(1).strip() if m else ""


# pp-glinfo 的 ---PARAMS--- 里，哪些标签是浮点标量 / 浮点二元组 / 整数二元组；其余都是整数标量。
_GL_FLOAT = {"MAX_TEXTURE_MAX_ANISOTROPY_EXT", "MAX_TEXTURE_LOD_BIAS"}
_GL_FVEC2 = {"ALIASED_POINT_SIZE_RANGE", "ALIASED_LINE_WIDTH_RANGE"}
_GL_IVEC2 = {"MAX_VIEWPORT_DIMS"}
# VS_/FS_ 前缀的着色器精度行 → precision 下 VERTEX_/FRAGMENT_ 的键
_GL_PREC_SH = {"VS": "VERTEX", "FS": "FRAGMENT"}


def gl_params_of(pkg):
    """真机 WebGL 可见的数值上限（伪装档的转接库照表回报 glGetIntegerv/Floatv/Integer64v/ShaderPrecisionFormat）。
    来源：包里 pp-glinfo 的 dump（gpu/glinfo.txt 的 ---PARAMS---…---END--- 段）。没有就返回 None——
    那时交给管家按显卡族兜底（agent/internal/phones/glparams.go 的 fallbackGLParams，目前有 Adreno 6xx/7xx/8xx）。
    写出的键和 Go 的 GLParams json 标签一致；值一律在管家侧再 clamp 到板子 Mali 上限（踩坑 #247/#248）。"""
    txt = pkg.text("gpu/glinfo.txt") or pkg.text("glinfo.txt")
    if not txt or "---PARAMS---" not in txt:
        return None
    seg = txt.split("---PARAMS---", 1)[1].split("---END---", 1)[0]
    out, prec = {}, {}
    for line in seg.splitlines():
        line = line.strip()
        if "=" not in line:
            continue
        name, val = line.split("=", 1)
        name, val = name.strip(), val.strip()
        if not name or not val:
            continue
        pre = name.split("_", 1)[0]
        try:
            if pre in _GL_PREC_SH:  # 着色器精度：VS_HIGH_FLOAT=127,127,23
                nums = [int(x) for x in val.split(",")]
                if len(nums) == 3:
                    prec[_GL_PREC_SH[pre] + "_" + name.split("_", 1)[1]] = nums
            elif name in _GL_FVEC2:
                out[name] = [float(x) for x in val.split(",")][:2]
            elif name in _GL_IVEC2:
                out[name] = [int(float(x)) for x in val.split(",")][:2]
            elif name in _GL_FLOAT:
                out[name] = float(val)
            else:
                out[name] = int(val)
        except ValueError:
            continue
    if prec:
        out["precision"] = prec
    return out or None


def gpu_info(pkg, props):
    """真机的显卡字符串（伪装档用：转接库照这个回答 glGetString）。没录的返回 None。"""
    info, egl_hw = {}, ""
    di = pkg.text("device_info.json")
    if di:
        try:
            g = json.loads(di).get("gpu") or {}
        except ValueError:
            g = {}
        egl_hw = g.get("eglHardware", "")
        # 两种写法：gles20.renderer……（带扩展列表）；glRenderer……（老一点的包，只有扩展数量，没有列表）
        info = {"vendor": g.get("gles20.vendor") or g.get("glVendor", ""), "renderer": g.get("gles20.renderer") or g.get("glRenderer", ""),
                "version": g.get("gles20.version") or g.get("glVersion", ""), "extensions": g.get("gles20.extensions") or g.get("glExtensions", "")}
    if not info.get("renderer"):
        # 我们采集的：dumpsys SurfaceFlinger 的「GLES: 厂商, 显卡名, 版本」，下一行是扩展列表
        sf = pkg.text("gpu/surfaceflinger.txt").splitlines()
        for i, l in enumerate(sf):
            m = re.match(r"\s*GLES: ([^,]+), ([^,]+), (.+)$", l)
            if m:
                info = {"vendor": m.group(1).strip(), "renderer": m.group(2).strip(), "version": m.group(3).strip(),
                        "extensions": sf[i + 1].strip() if i + 1 < len(sf) and sf[i + 1].strip().startswith("GL_") else ""}
                break
    if not info.get("renderer"):
        return None
    m = re.match(r"OpenGL ES (\d)\.(\d)", info.get("version", ""))
    info["glsl"] = f"OpenGL ES GLSL ES {m.group(1)}.{m.group(2)}0" if m and m.group(1) >= "3" else ("OpenGL ES GLSL ES 1.00" if m else "")
    info["egl"] = props.get("ro.hardware.egl", "") or egl_hw
    info["vulkan"] = props.get("ro.hardware.vulkan", "")
    gp = gl_params_of(pkg)  # 包里录了 pp-glinfo 的数值参数就带上（没有则管家按显卡族兜底）
    out = {k: v for k, v in info.items() if v}
    if gp:
        out["glParams"] = gp
    return out


def display_of(pkg):
    out = {}
    d = pkg.text("display.json")
    if d:
        try:
            j = json.loads(d)
            mode = (j.get("displayModes") or [{}])[0]
            # densityDpi 优先在 display.json 找，没有再从 device_info.json 兜底（有的包 dpi 只在那里，如三星 S24）
            dens = re.search(r'"(?:densityDpi|logicalDensityDpi|dpi)"\s*:\s*(\d+)', d) \
                or re.search(r'(?:densityDpi|logicalDensityDpi)[\\"\s]*:\s*(\d+)', pkg.text("device_info.json") or "")
            out = {"w": int(mode.get("physicalWidth", 0)), "h": int(mode.get("physicalHeight", 0)),
                   "refresh": round(float(mode.get("refreshRate", 60))), "dpi": int(dens.group(1)) if dens else None}
        except Exception:
            out = {}
    if not out:
        t = pkg.text("display.txt")
        m, dm = re.search(r"Physical size: (\d+)x(\d+)", t), re.search(r"Physical density: (\d+)", t)
        rr = re.findall(r"fps=([\d.]+)", t)
        if m:
            out = {"w": int(m.group(1)), "h": int(m.group(2)), "dpi": int(dm.group(1)) if dm else None,
                   "refresh": round(max(float(x) for x in rr)) if rr else 60}
    # dpi 合理性护栏：真机出厂逻辑宽度都在 320~440dp，超出多半是采集时开了「放大显示」，这个 dpi 不可信，丢弃
    if out.get("dpi") and out.get("w"):
        dpw = out["w"] / out["dpi"] * 160
        if not (320 <= dpw <= 440):
            out["dpi"] = None
    return out


BUILD_MAP = {  # 魔云腾 device_info.json 的 prop.Build.* / VERSION.* → ro.* 属性（兜底单文件导入用）
    "Build.MODEL": "ro.product.model", "Build.BRAND": "ro.product.brand", "Build.MANUFACTURER": "ro.product.manufacturer",
    "Build.DEVICE": "ro.product.device", "Build.PRODUCT": "ro.product.name", "Build.FINGERPRINT": "ro.build.fingerprint",
    "Build.HARDWARE": "ro.hardware", "Build.BOARD": "ro.board.platform", "Build.ID": "ro.build.id",
    "Build.TYPE": "ro.build.type", "Build.TAGS": "ro.build.tags", "Build.DISPLAY": "ro.build.display.id",
    "Build.MARKETNAME": "ro.product.marketname", "Build.ODM_MARKETNAME": "ro.product.marketname",
    "VERSION.RELEASE": "ro.build.version.release", "VERSION.INCREMENTAL": "ro.build.version.incremental",
    "VERSION.SECURITY_PATCH": "ro.build.version.security_patch",
}


def di_build_props(pkg):
    """从 device_info.json 的 prop.Build.* 抽出 ro.* 属性（兜底单文件导入用，zip 包里有 props.txt 就用不着）。"""
    b = (device_info(pkg).get("prop") or {}).get("Build") or {}
    out = {}
    for k, ro in BUILD_MAP.items():
        v = b.get(k)
        if isinstance(v, str) and v and v != "unknown":
            out[ro] = v.replace("\\/", "/")
    return out


def device_info(pkg):
    """魔云腾新格式的 device_info.json（解析不了返回 {}）。"""
    try:
        j = json.loads(pkg.text("device_info.json") or "{}")
        return j if isinstance(j, dict) else {}
    except ValueError:
        return {}


def kernel_of(pkg):
    """真机内核版本号 + 编译信息（uname -r / uname -v）：我们的采集包读 proc/version；魔云腾包读 kernel.json 或
    device_info.json 里的 kernel.dg_config（uname.version 结尾多一个 aarch64，是它的采集工具把 uname -a 切错了）。"""
    m = re.match(r"Linux version (\S+) .*?(#\d+ .+?)\s*$", pkg.text("proc/version").strip(), re.S)
    if m:
        return m.group(1), m.group(2)
    dg = ((device_info(pkg).get("kernel") or {}).get("dg_config") or {})
    rel = dg.get("kernel.uname.release") or ""
    if not rel:
        try:
            rel = json.loads(pkg.text("kernel.json") or "{}").get("kernelVersion", "")
        except ValueError:
            rel = ""
    build = re.sub(r"\s+(aarch64|armv8l|Toybox)$", "", (dg.get("kernel.uname.version") or "").strip())
    if not rel:
        m = re.search(r'"uname"\s*:\s*"Linux \S+ (\S+) (#.*?)\s+aarch64', pkg.text("device_info.json"))
        if m:
            rel, build = m.group(1), build or m.group(2)
    return rel.strip(), (build if build.startswith("#") else "")


STORAGE_SIZES = (16, 32, 64, 128, 256, 512, 1024, 2048)


def storage_of(pkg):
    """/data 的真实总字节数（真机 256GB 的 /data 大约 241GB：系统分区占了一块）和标称容量（GB）。"""
    total = 0
    try:
        total = int((json.loads(pkg.text("storage.json") or "{}").get("internal") or {}).get("totalSpace") or 0)
    except (ValueError, AttributeError):
        pass
    di = device_info(pkg)
    total = total or int(((di.get("storage") or {}).get("internal") or {}).get("totalBytes") or 0)
    total = total or int(((di.get("kernel") or {}).get("dg_config") or {}).get("kernel.disk.data.total") or 0)
    if not total:                                   # 我们的采集包：df -k /data
        m = re.search(r"^\S+\s+(\d+)\s+\d+\s+\d+\s+\d+%\s+/data\s*$", pkg.text("storage.txt"), re.M)
        total = int(m.group(1)) * 1024 if m else 0
    if total < 8e9:
        return 0, 0
    return total, next((g for g in STORAGE_SIZES if g * 1e9 >= total), 0)


def features_of(pkg):
    """系统特性列表（pm list features），每项 "名字" 或 "名字=版本"。"""
    out = []
    for line in pkg.text("features.txt").splitlines():
        line = line.strip()
        if line.startswith("feature:") and not line.startswith("feature:reqGlEsVersion"):
            out.append(line[len("feature:"):])
    if out:
        return out
    feats = []
    try:
        j = json.loads(pkg.text("features.json") or "{}")
        feats = j.get("features") or []
    except ValueError:
        pass
    feats = feats or ((device_info(pkg).get("pm") or {}).get("features") or [])
    for f in feats:
        n = (f or {}).get("name")
        if n:
            v = f.get("version") or 0
            out.append(f"{n}={v}" if v else n)
    return out


def syslibs_of(pkg):
    """真机系统共享库名（getSystemSharedLibraryNames）。魔云腾包 systemLib.json
    {"systemSharedLibraryNames":[...]}；兜底用 libraries.txt（pm list libraries 原样，"library:X" 行）。
    管家开机前生成权限 XML 注入，让 pm list libraries 和真机一致（见 syslibs.go）。"""
    out = []
    try:
        j = json.loads(pkg.text("systemLib.json") or "{}")
        out = j.get("systemSharedLibraryNames") or []
    except ValueError:
        out = []
    if not out:
        for line in (pkg.text("libraries.txt") or "").splitlines():
            line = line.strip()
            if line.startswith("library:"):
                out.append(line[len("library:"):])
    seen, res = set(), []
    for n in out:
        n = (n or "").strip()
        if n and n not in seen:
            seen.add(n)
            res.append(n)
    return res


def sensors_of(pkg):
    """真机传感器清单：[{type, name, vendor, version, maxRange, resolution, power, minDelay, maxDelay, fifoRes, fifoMax, flags}]。
    魔云腾包 sensor.json 有全套；我们的采集包是 dumpsys sensorservice 文本（没有量程 / 精度 / 功耗，留 0 = 用 HAL 自己的）。"""
    out = []
    try:
        j = json.loads(pkg.text("sensor.json") or "{}")
    except ValueError:
        j = {}
    lst = j.get("sensor_list") if isinstance(j, dict) else None
    if not lst:
        lst = ((device_info(pkg).get("sensor") or {}).get("sensorList") or (device_info(pkg).get("sensor") or {}).get("sensor_list") or [])
    for x in lst or []:
        if not isinstance(x, dict) or not x.get("name") or not x.get("type"):
            continue
        out.append({"type": int(x["type"]), "name": str(x["name"]), "vendor": str(x.get("vendor") or ""), "version": int(x.get("version") or 1),
                    "maxRange": float(x.get("maximum_range") or x.get("maxRange") or 0), "resolution": float(x.get("resolution") or 0),
                    "power": float(x.get("power") or 0), "minDelay": int(x.get("mMinDelay", x.get("minDelay", 0)) or 0),
                    "maxDelay": int(x.get("mMaxDelay", x.get("maxDelay", 0)) or 0), "fifoRes": int(x.get("mFifoReservedEventCount") or 0),
                    "fifoMax": int(x.get("mFifoMaxEventCount") or 0), "flags": int(x.get("mFlags") or 0)})
    if out:
        return out
    lines = pkg.text("sensors.txt").splitlines()
    for i, l in enumerate(lines):
        m = re.match(r"^\s*0x[0-9a-f]+\)\s*(.+?)\s*\|\s*(.*?)\s*\|\s*ver:\s*(\d+)\s*\|\s*type:\s*\S+\((\d+)\).*?flags:\s*0x([0-9a-f]+)", l)
        if not m:
            continue
        nxt = lines[i + 1] if i + 1 < len(lines) else ""
        hz = lambda k: float(re.search(k + r"=([\d.]+)Hz", nxt).group(1)) if re.search(k + r"=([\d.]+)Hz", nxt) else 0
        fifo = re.search(r"FIFO \(max,reserved\) = \((\d+), (\d+)\)", nxt)
        maxr, minr = hz("maxRate"), hz("minRate")
        out.append({"type": int(m.group(4)), "name": m.group(1), "vendor": m.group(2), "version": int(m.group(3)),
                    "maxRange": 0, "resolution": 0, "power": 0,
                    "minDelay": int(round(1e6 / maxr)) if maxr else (-1 if "one-shot" in nxt else 0),
                    "maxDelay": int(round(1e6 / minr)) if minr else 0,
                    "fifoRes": int(fifo.group(2)) if fifo else 0, "fifoMax": int(fifo.group(1)) if fifo else 0,
                    "flags": int(m.group(5), 16)})
    # dumpsys 里还有安卓自己融合出来的（厂商 AOSP、句柄 0x5f...），不是硬件传感器
    return [x for x in out if x["vendor"] != "AOSP"]


def codecs_of(pkg):
    """真机的硬件编解码器：[{name, canonical, type, encoder}]（别名的 canonical 是它指向的编解码器）。
    魔云腾包 mediaCode.json（MediaCodecList 原样）；我们的采集包是 codecs/ 下的 media_codecs*.xml。软件的（c2.android / OMX.google）不要。"""
    out = []
    try:
        lst = json.loads(pkg.text("mediaCode.json") or "[]")
    except ValueError:
        lst = []
    if isinstance(lst, dict):
        lst = lst.get("mediaList") or lst.get("codecs") or lst.get("codecList") or []
    if not lst:
        lst = ((device_info(pkg).get("codec") or {}).get("codecs") or [])
    soft = re.compile(r"^(c2\.android\.|OMX\.google\.|c2\.google\.)|ffmpeg|\.sw\.|soft", re.I)
    for x in lst if isinstance(lst, list) else []:
        if not isinstance(x, dict) or not x.get("getName"):
            continue
        name = x["getName"]
        # 老一点的格式没有「硬件 / 编码器」标志：按名字猜（只要视频的、非软件的；.secure 是加密播放专用，不要）
        hw = x.get("isHardwareAccelerated")
        types = x.get("getSupportedTypes") or []
        if hw is None:
            hw = not soft.search(name) and all(t.startswith("video/") for t in types)
        if not hw or name.endswith(".secure"):
            continue
        enc = x.get("isEncoder")
        if enc is None:
            enc = "encoder" in name.lower()
        for t in types:
            out.append({"name": name, "canonical": x.get("getCanonicalName") or name, "type": t, "encoder": bool(enc)})
    if out:
        return out
    for fname in sorted(k for k in pkg.files if k.startswith("codecs/")):
        enc = None
        for m in re.finditer(r"<(/?)(Encoders|Decoders)>|<MediaCodec\s+name=\"([^\"]+)\"(?:\s+type=\"([^\"]+)\")?[^>]*?(/?)>(.*?)(?:</MediaCodec>|(?=<MediaCodec)|$)",
                             pkg.text(fname), re.S):
            if m.group(2):
                enc = (m.group(2) == "Encoders") if not m.group(1) else None
                continue
            name = m.group(3)
            if soft.match(name):
                continue
            body = m.group(6) or ""
            types = [m.group(4)] if m.group(4) else re.findall(r"<Type\s+name=\"([^\"]+)\"", body)
            e = enc if enc is not None else ("encoder" in name.lower())
            for t in types:
                out.append({"name": name, "canonical": name, "type": t, "encoder": e})
                for a in re.findall(r"<Alias\s+name=\"([^\"]+)\"", body):
                    out.append({"name": a, "canonical": name, "type": t, "encoder": e})
    return out


def audio_profile(raw):
    """只导入主音频模块支持的参数。外接设备的连接状态和端口 ID 由 Android 分配。"""
    if not isinstance(raw, dict):
        return {}
    result = {}
    for key in ("driverName", "author"):
        value = raw.get(key)
        if isinstance(value, str) and value.strip():
            result[key] = " ".join(value.split())[:120]
    for key in ("earpiece", "wiredHeadset", "bluetoothSco"):
        if isinstance(raw.get(key), bool):
            result[key] = raw[key]
    mics = raw.get("microphones", raw.get("mirInfo", []))
    if isinstance(mics, list):
        for m in mics[:64]:
            if not isinstance(m, dict) or m.get("type", 15) != 15:
                continue
            name = m.get("description")
            if not isinstance(name, str) or not name.strip():
                continue
            mic = {"description": " ".join(name.split())[:64]}
            for key, limit in (("location", 3), ("directionality", 5)):
                x = m.get(key)
                if type(x) is int and 0 <= x <= limit:
                    mic[key] = x
            for key in ("minSpl", "maxSpl", "sensitivity"):
                x = m.get(key)
                if type(x) in (int, float) and -500 <= x <= 500:
                    mic[key] = x
            if m.get("address") in ("bottom", "back"):
                mic["address"] = m["address"]
            elif m.get("getInternalDeviceType") in (-2147483520, 2147483776):
                mic["address"] = "back"
            elif m.get("getInternalDeviceType") in (-2147483644, 2147483652):
                mic["address"] = "bottom"
            result.setdefault("microphones", []).append(mic)
            if len(result["microphones"]) == 32:
                break
    return result


def audio_of(pkg):
    import xml.etree.ElementTree as ET
    data = {}
    for f in ("primary_audio_policy_configuration.xml", "audio_policy_configuration.xml"):
        text = pkg.text("audio/" + f) or pkg.text(f)
        if not text or len(text) > 262144 or "<!DOCTYPE" in text:
            continue
        try:
            root = ET.fromstring(text)
        except ET.ParseError:
            continue
        ports = {port.get("type", "") for mod in root.iter("module") if mod.get("name") == "primary"
                 for port in mod.findall("devicePorts/devicePort")}
        if "AUDIO_DEVICE_OUT_SPEAKER" in ports:
            data.update(earpiece="AUDIO_DEVICE_OUT_EARPIECE" in ports,
                        wiredHeadset=any(t.startswith("AUDIO_DEVICE_OUT_WIRED_") for t in ports),
                        bluetoothSco=any(t.startswith("AUDIO_DEVICE_OUT_BLUETOOTH_SCO") for t in ports))
            break
    card = re.search(r"^\s*0\s+\[[^\]]+\]\s*:\s*([^\r\n]+)", pkg.text("audio/cards.txt") or pkg.text("proc/asound/cards"), re.M)
    if card:
        data["driverName"] = card.group(1).strip()[:120]
    data.update(audio_profile(device_info(pkg).get("audio")))
    try:
        data.update(audio_profile(json.loads(pkg.text("audio.json") or "{}")))
    except ValueError:
        pass
    return data


def camera_entries(raw):
    """Accept a list, camera/cameras, or camera.cameras from a capture."""
    if isinstance(raw, dict):
        raw = raw.get("cameras") if raw.get("cameras") is not None else raw.get("camera")
    if isinstance(raw, dict):
        raw = raw.get("cameras")
    return raw if isinstance(raw, list) else []


def camera_profiles(*sources):
    """Keep separate camera IDs even if they have the same facing or optics."""
    import math
    def number(v):
        if isinstance(v, bool):
            return None
        try:
            value = float(v)
            return value if math.isfinite(value) else None
        except (TypeError, ValueError, OverflowError):
            return None

    def camera_id(x):
        if isinstance(x, dict):
            for key in ("cameraId", "id", "camera_id"):
                value = x.get(key)
                if type(value) in (int, str) and str(value).strip():
                    return str(value).strip()[:64]
        return None

    def parse(x, cid):
        if not isinstance(x, dict):
            return None
        ch = x.get("characteristics")
        if not isinstance(ch, dict):
            ch = {}
        def field(key, tag):
            return x.get(key) if x.get(key) is not None else ch.get("android." + tag)
        def first(v):
            return (v[0] if v else None) if isinstance(v, list) else v
        facing = str(first(field("facing", "lens.facing"))).strip().lower()
        facing = {"0": "front", "1": "back"}.get(facing, facing)
        if facing not in ("front", "back"):
            return None
        c = {"cameraId": cid, "facing": facing}
        parent = x.get("parentId", x.get("parent_id"))
        if parent not in (-1, "-1", None):
            c["parentId"] = str(parent)[:64]
        sizes = []
        def size(pair):
            if isinstance(pair, str):
                pair = pair.lower().split("x")
            if isinstance(pair, list) and len(pair) == 2:
                w, h = map(number, pair)
                if w and h and 1 <= w <= 65536 and 1 <= h <= 65536:
                    sizes.append((int(w), int(h)))
        size(ch.get("android.sensor.info.pixelArraySize"))
        size([x.get("width"), x.get("height")])
        for key in ("streamConfigurationMap", "supportedSizes"):
            if sizes:
                break
            raw = x.get(key)
            size(raw)
            if not sizes and isinstance(raw, list):
                for pair in raw:
                    size(pair)
        if sizes:
            c["width"], c["height"] = max(sizes, key=lambda s: s[0]*s[1])
        for key, tag in (("focalLengths", "lens.info.availableFocalLengths"),
                         ("apertures", "lens.info.availableApertures"),
                         ("physicalSize", "sensor.info.physicalSize")):
            vals = field(key, tag)
            if not isinstance(vals, list):
                vals = [vals]
            vals = [round(v, 6) for v in map(number, vals) if v and 0 < v <= 10000]
            if vals and (key != "physicalSize" or len(vals) == 2):
                c[key] = vals
        ori = number(first(field("orientation", "sensor.orientation")))
        if ori in (0, 90, 180, 270):
            c["orientation"] = int(ori)
        return c

    out = {}
    for items in sources:
        # Prefer the list index for anonymous cameras, unless it belongs to
        # another camera in this file. Explicit IDs can still match across files.
        reserved = {camera_id(item) for item in items}
        spare = len(items)
        for i, item in enumerate(items):
            cid = camera_id(item)
            if cid is None:
                cid = str(i)
                if cid in reserved:
                    while str(spare) in reserved:
                        spare += 1
                    cid = str(spare)
                    spare += 1
            c = parse(item, cid)
            if not c:
                continue
            # Two files can describe the same ID. Keep camera.json calibration
            # and let device_info supply missing sizes and additional lenses.
            key = (c["facing"], c["cameraId"])
            entry = out.setdefault(key, {})
            for k, v in c.items():
                entry.setdefault(k, v)
    return [c for c in out.values() if c.get("width") and c.get("height")]


def cameras_of(pkg):
    try:
        raw = json.loads(pkg.text("camera.json") or "null")
    except ValueError:
        raw = None
    return camera_profiles(camera_entries(raw), camera_entries(device_info(pkg)))


def build_props_from(pkg, props):
    # 我们的采集包有各分区 build.prop 原文件：用 extract-buildprops.py 的规则（按加载顺序合并）
    bp = {k: v for k, v in pkg.files.items() if k.startswith("buildprop/")}
    if bp:
        import importlib.util, tempfile
        eb_path = next(p for p in (os.path.join(HERE, "extract-buildprops.py"), os.path.join(os.path.dirname(HERE), "extract-buildprops.py")) if os.path.exists(p))
        spec = importlib.util.spec_from_file_location("eb", eb_path)
        eb = importlib.util.module_from_spec(spec); spec.loader.exec_module(eb)
        with tempfile.TemporaryDirectory() as d:
            for k, v in bp.items():
                open(os.path.join(d, k[len("buildprop/"):]), "wb").write(v)
            out, _ = eb.extract(d, sku=props.get("ro.boot.hardware.sku") or None)
            return out
    return {k: v for k, v in sorted(props.items()) if v and any(r.match(k) for r in KEEP)}


def scrub_eng_build_props(bp):
    """清掉工程版采集留下的 eng.* 版本号（有的魔云腾包是从工程机采的，如 vivo V2170A：主指纹里是正式值
    compiler09241555，但各分区 ro.*.build.version.incremental / ro.build.description 却是 eng.compil.*——
    `eng.` 一查就露，而且和主指纹对不上）。做法：从主指纹取正式 incremental，把带 eng. 的 incremental 和
    description 里的 eng 版本号都换成它；厂商分区本来就不同的正式值（compiler…）不动。只在主指纹本身干净时做。"""
    fp = bp.get("ro.build.fingerprint", "")
    parts = fp.split("/")
    if len(parts) < 2:
        return bp
    real_inc = parts[-2].split(":")[0]          # brand/product/device:rel/id/INCREMENTAL:tags
    if not real_inc or re.search(r"eng\.|test-keys|userdebug|redroid", real_inc, re.I):
        return bp                               # 主指纹自己就脏，取不到干净值，别乱改
    out = dict(bp)
    for k, v in bp.items():
        if k.endswith(".build.version.incremental") and re.search(r"eng\.|userdebug", v, re.I):
            out[k] = real_inc
    desc = out.get("ro.build.description", "")
    if re.search(r"eng\.", desc, re.I):
        out["ro.build.description"] = re.sub(r"\beng\.\S+", real_inc, desc)  # 描述里的 eng.* 版本号换成正式值
    return out


def mem_gb(meminfo):
    m = re.search(r"MemTotal:\s+(\d+)", meminfo)
    if not m:
        return None
    gb = int(m.group(1)) / 1024 / 1024
    for std in (2, 3, 4, 6, 8, 12, 16, 18, 24):
        if gb <= std:
            return std
    return round(gb)


def slug(s):
    return re.sub(r"[^a-z0-9]+", "-", s.lower()).strip("-")


import math

def reconcile_hardware(j, v):
    # Canonical Model fields are top-level. Accept older nested profiles, but
    # never silently pick one of two incompatible hardware inventories.
    for key in ("features", "sensors", "androidVersions", "batteryDesignMah"):
        if key not in v:
            continue
        if key in j and j[key] != v[key]:
            raise ValueError(f"{key} 与 values.{key} 冲突，请只保留一种定义")
        j[key] = v.pop(key)
        print(f"• 已将 values.{key} 规范到机型顶层")
    if "batteryDesignMah" in j:
        n = j["batteryDesignMah"]
        if type(n) is not int or not 100 <= n <= 50000:
            raise ValueError("batteryDesignMah 应为 100 至 50000 之间的整数，单位 mAh")
    for key in ("features", "sensors", "androidVersions"):
        entries = j.get(key)
        if entries is None:
            if key == "androidVersions":
                j[key] = []  # Unknown capture versions, independent of validation targets.
            else:
                j.pop(key, None)
            continue
        if not isinstance(entries, list):
            raise ValueError(f"{key} 必须为列表")
        for i, x in enumerate(entries):
            if key == "sensors":
                if not isinstance(x, dict) or type(x.get("type")) is not int or not 0 < x["type"] <= 2147483647:
                    raise ValueError(f"sensors[{i}].type 必须为正整数")
                for field in ("name", "vendor"):
                    if field in x and not isinstance(x[field], str):
                        raise ValueError(f"sensors[{i}].{field} 必须为字符串")
                for field in ("flags","minDelay","maxDelay","fifoRes","fifoMax","version"):
                    if field in x and type(x[field]) is not int:
                        raise ValueError(f"sensors[{i}].{field} 必须为整数")
                for field in ("resolution","power","maxRange"):
                    if field in x and (type(x[field]) not in (float,int) or not math.isfinite(x[field])):
                        raise ValueError(f"sensors[{i}].{field} 必须为有限数值")
            elif key == "features":
                if not isinstance(x, str) or not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.:+/-]*(?:=-?[0-9]+)?", x):
                    raise ValueError(f"features[{i}] 需要特性名称或 名称=版本")
            elif type(x) is not int or x <= 0:
                raise ValueError(f"androidVersions[{i}] 必须为正整数")


def store_targets(prof):
    # Model Android versions describe captured releases. Creation permits upgrades.
    versions = prof.get("androidVersions") or (prof.get("values") or {}).get("androidVersions") or []
    if not isinstance(versions, list) or any(type(v) is not int or v < 1 for v in versions):
        raise ValueError("androidVersions 必须为正整数列表")
    return [v for v in (15, 16) if v >= min(versions, default=0)]


def gms_power(pkg, prof):
    if not store_targets(prof):return
    sources=[prof,prof.get("values") or {}]
    for name in ("device_info.json","battery.json"):
        raw=pkg.files.get(name)
        if raw and len(raw)<=8*1024*1024:
            try:
                obj=json.loads(raw)
                if isinstance(obj,dict):sources.append(obj)
            except (ValueError,UnicodeError):pass
    found=set()
    for key in ("charge_full_design","sys/class/power_supply/battery/charge_full_design"):
        if key in pkg.files:sources.append({"charge_full_design":pkg.files[key].decode("ascii","replace").strip()})
    for obj in sources:
        for x in (obj,obj.get("battery"),obj.get("gmsPower")):
            if not isinstance(x,dict):continue
            for k,scale in (("batteryDesignMah",1),("designCapacityMah",1),("chargeFullDesignUah",1000),("charge_full_design",1000)):
                if k not in x:continue
                n=x[k]
                if isinstance(n,str) and re.fullmatch(r"[0-9]{1,9}",n.strip()):n=int(n)
                if type(n)!=int or not 100*scale<=n<=50000*scale:
                    raise ValueError("商店版容量字段无效 "+k)
                found.add((n+scale//2)//scale)
    g=prof.get("gmsPower",{})
    if not isinstance(g,dict):raise ValueError("gmsPower 应为对象")
    if len(found)>1:raise ValueError("商店版设计容量冲突，请核对 mAh 与 µAh")
    out={}
    if found and not prof.get("batteryDesignMah"):out["designCapacityMah"]=next(iter(found))
    for k,lo,hi in (("healthPercent",1,100),("cycles",0,100000)):
        if k in g:
            if type(g[k])!=int or not lo<=g[k]<=hi:raise ValueError("gmsPower."+k+" 超出范围")
            out[k]=g[k]
    if out:prof["gmsPower"]=out
    elif "gmsPower" in prof:prof.pop("gmsPower")
    if not found:print("⚠ 15/16 商店版未采集设计容量，将使用 5000 mAh 测试值")


def check_store_graphics(prof, host_gpu, warnings, errors):
    # Declarations are metadata. Never overwrite them with a board default.
    gpu = prof.get("gpu", {})
    if not isinstance(gpu, dict):
        errors.append("gpu 必须为对象")
        return
    family = prof.get("gpuFamily") or gpu.get("renderer")
    if not isinstance(family, str) or family.strip().lower() in ("", "unknown"):
        warnings.append("缺 GPU 型号，需运行图形验收")
    elif host_gpu and family.strip().casefold() != host_gpu.strip().casefold():
        warnings.append("档案 GPU 与主机配置不同，需核对实际图形能力")
    params = gpu.get("glParams", {})
    if not isinstance(params, dict):
        errors.append("gpu.glParams 必须为对象")
        return
    if "MAX_TEXTURE_SIZE" not in params:
        warnings.append("缺纹理上限，按运行时实测记录")
    else:
        limit = params["MAX_TEXTURE_SIZE"]
        if type(limit) is not int or not 0 < limit <= 2147483647:
            errors.append("MAX_TEXTURE_SIZE 需要正整数且不超过 2147483647")
        elif host_gpu == "Mali-G610" and limit > 16383:
            warnings.append("纹理上限超过当前板型参考值，需实测复核")


def q1_preflight(prof, host_gpu=None):
    # Shared library: retain the original profile. Results gate only managed boots.
    targets=store_targets(prof)
    if not targets:
        return None
    warnings,errors,skipped=[],[],[]
    check_store_graphics(prof, host_gpu, warnings, errors)
    if not prof.get("androidVersions"):
        warnings.append("未记录采集安卓版本，需实机确认")
    if not prof.get("features"):
        warnings.append("缺系统特性清单，使用镜像配置")
    v=prof.get("values") or {}
    if not v.get("model"):warnings.append("缺机型名称，核对基础信息")
    for k in ("dpi","refreshRate"):
        n=v.get(k)
        if n is None:warnings.append(k+" 缺失，使用默认值")
        elif type(n) not in (int,float) or not math.isfinite(n) or n<=0:errors.append(k+" 必须为正数")
    sz=v.get("resolution")
    if sz is None:warnings.append("缺分辨率，沿用系统配置")
    elif not isinstance(sz,dict) or any(type(sz.get(k))!=int or sz[k]<=0 for k in ("w","h")):errors.append("分辨率需要正整数 w、h")
    seen=set()
    modes={}
    for s in prof.get("sensors",[]):
        t=s["type"]; f=s.get("flags",0)
        if not 0<=f<=0xffffffff or s.get("resolution",0)<0 or s.get("maxRange",0)<0:
            errors.append("无效的传感器标记、量程或精度 type="+str(t))
        if t == 36 and not 0 <= s.get("maxRange", 0) <= 360:
            errors.append("铰链角度超出范围")
        if (t,f) in seen and t<65536:warnings.append("同模式传感器重复 type="+str(t))
        seen.add((t,f));modes.setdefault(t,set()).add(f&1)
    for t in (1,2,4,5,6,8,14,16,18,19,35):
        if len(modes.get(t,()))>1:warnings.append("多种唤醒模式仅按现有通道注册 type="+str(t))
    fallback=sorted({1,2,4,5,8}-set(modes))
    if fallback:warnings.append("基础传感器按默认配置补齐 "+str(fallback))
    if 32 in modes:skipped.append("动态外设未接入时不验收类型 32")
    cams=prof.get("cameras") or []
    if len(cams)>32:errors.append("相机数超过 32")
    if not cams:warnings.append("未提供镜头清单，使用镜像配置")
    for idx,c in enumerate(cams):
        if not c.get("apertures") or not c.get("focalLengths"):warnings.append("镜头 %d 缺焦距或光圈，使用模板"%idx)
        if not (640<=c.get("width",0)<=12000 and 480<=c.get("height",0)<=12000):warnings.append("镜头 %d 的分辨率将回退"%idx)
    mics=(prof.get("audio") or {}).get("microphones") or []
    if not mics:warnings.append("未提供麦克风参数")
    if len(mics)>1:skipped.append("多麦条目共用单声道")
    if any(not m.get("address") for m in mics):warnings.append("麦克风缺位置，按默认路由")
    feats={}
    for s in prof.get("features",[]):
        k,_,ver=s.partition("=")
        if k in feats and feats[k]!=ver:errors.append("系统特性版本冲突 "+k)
        feats[k]=ver
    fs={k[17:] for k in feats if k.startswith("android.hardware.")}
    if "nfc" not in fs and any(k.startswith("nfc.") for k in fs):warnings.append("缺基础 NFC，单独子特性不启用")
    if "nfc" in fs:skipped.append("按镜像自动补充 NFC 启动依赖")
    pending=sorted(fs & {"camera.concurrent","audio.pro","audio.low_latency","wifi.passpoint","wifi.direct","wifi.aware","wifi.rtt","usb.host","bluetooth_le.channel_sounding","fingerprint","biometrics.face","telephony.ims","telephony.satellite","telephony.euicc"})
    if pending:skipped.append("按后端支持情况开放 "+", ".join(pending))
    if not (prof.get("batteryDesignMah") or prof.get("gmsPower",{}).get("designCapacityMah")):warnings.append("设计容量未采集，采用 5000 mAh")
    return dict(id=prof["id"],targets=targets,warnings=list(dict.fromkeys(warnings)),blocked=list(dict.fromkeys(errors)),limits=skipped)

def show_q1(prof, host_gpu=None):
    prof.pop("q1Validation",None)
    result=q1_preflight(prof, host_gpu)
    if result is None:return
    prof["q1Validation"]=result
    print("• 商店版校验 "+result["id"]+" 适用版本 "+str(result["targets"]))
    for kind,prefix in [("blocked","⚠ 商店版禁止启动"),("warnings","⚠ 商店版提醒"),("limits","• 能力范围")]:
        for msg in result[kind]:print(prefix+" · "+msg)


def hardware_report(prof):
    missing = [k for k in ("sensors", "features", "cameras", "audio") if not prof.get(k)]
    if missing:
        print("⚠ 参数缺失，将使用镜像或设备默认配置 " + ", ".join(missing))
    types = {x["type"] for x in prof.get("sensors", [])}
    extra = sorted(t for t in types if t < 65536 and t not in {1,2,3,4,5,6,8,9,10,11,14,15,16,17,18,19,20,22,25,27,29,30,35,36})
    motion = {17:5,22:7,25:5,27:2,29:4,30:4,36:3}
    if store_targets(prof):
        seen=set()
        for s in prof.get("sensors", []):
            t=s["type"]
            if t not in motion:
                continue
            flags=s.get("flags",0)
            if flags<0 or flags>0xffffffff:
                raise ValueError(f"类型 {t} flags 超出范围")
            if t==36 and not 0 <= s.get("maxRange",0) <= 360:
                raise ValueError("铰链角度量程应为 0 至 360 度")
            mode=motion[t] | (flags & 1 if t in (27,29,30) else 0)
            if flags & 7 != mode:
                print(f"⚠ 类型 {t} 原始标记保留，虚拟事件按模式 {mode} 配置")
            if (t,mode) in seen:
                print(f"⚠ 类型 {t} 同变体重复，合并为一个虚拟通道")
            seen.add((t,mode))
        if seen:
            print("• 15/16 商店版虚拟事件（类型/模式）", sorted(seen))
        if 36 not in types and any(f.split("=")[0]=="android.hardware.sensor.hinge_angle" for f in prof.get("features",[])):
            print("⚠ 仅有铰链特性，缺少传感器清单，暂不启用")
    if extra:
        print("⚠ 当前 15/16 商店版无直接数据源的标准传感器类型 " + ", ".join(map(str,extra)))
    if any(t >= 65536 for t in types):
        print("⚠ 厂商私有传感器已保留在档案中，不自动注册")
    print("• 硬件清单 传感器 %d 类，系统特性 %d 项，镜头 %d 个，麦克风 %d 条" % (
        len(types), len(prof.get("features") or []), len(prof.get("cameras") or []),
        len((prof.get("audio") or {}).get("microphones") or [])))


def normalize_model_json(j, host_gpu, src):
    """兜底导入：已经是机型档的 JSON，补齐必要字段直接用（缺的按板子默认）。"""
    v = j.get("values")
    if v is None:
        v = {}
    if not isinstance(v, dict):
        raise ValueError("机型档的 values 应为对象")
    for key in ("brand", "manufacturer", "model", "marketName", "socModel", "boardPlatform"):
        if not v.get(key) and isinstance(j.get(key), str):
            v[key] = j[key]
    brand = v.get("brand") or j.get("brand") or ""
    model = v.get("model") or j.get("model") or ""
    mid = j.get("id") or slug(f"{brand}-{model}") or slug(os.path.basename(src)) or "imported-model"
    if isinstance(j.get("powerAnimation"), dict):
        v["powerAnimation"] = j.pop("powerAnimation")
    j["values"] = v
    reconcile_hardware(j, v)
    if not isinstance(mid, str) or not mid or mid in (".", "..") or "/" in mid or "\\" in mid or "\x00" in mid:
        raise ValueError("机型 ID 无效")
    j["id"] = mid
    j["schema"] = j.get("schema") or 1
    j["local"] = True
    j["source"] = j.get("source") or "imported-json"
    j["verified"] = bool(j.get("verified"))
    # 显卡家族缺 → 按板子（不伪装显卡，App 看到板子 Mali；一致档）
    if not j.get("gpuFamily"):
        j["gpuFamily"] = host_gpu
        j["tier"] = "consistent"
        j["verifyNote"] = (j.get("verifyNote") or "") + "；⚠兜底：缺显卡数据，按板子显卡处理"
    j.setdefault("tier", "consistent" if j.get("gpuFamily") == host_gpu else "disguised")
    j.setdefault("verifyNote", f"兜底导入自 {os.path.basename(src)}")
    j.setdefault("market", "GLOBAL")
    if store_targets(j):
        # Legacy captures can intentionally inherit audio defaults and override
        # a single route at top level. Keep that established merge contract.
        keys = ("cameras", "audio", "gmsPower") if set(j.get("androidVersions") or []) & {15, 16} else ("cameras", "gmsPower")
        for key in keys:
            if key in j and key in v and j[key]!=v[key]:
                raise ValueError(key+" 与 values."+key+" 冲突")
        if "gmsPower" in v and "gmsPower" not in j:j["gmsPower"]=v["gmsPower"]
    camera_source = j if j.get("cameras") is not None or j.get("camera") is not None else v
    entries = camera_entries(camera_source)
    if not entries and camera_source.get("cameras"):
        raise ValueError("摄像头列表格式错误")
    if entries or "cameras" in camera_source:
        j["cameras"] = camera_profiles(entries)
        if entries and not j["cameras"]:
            raise ValueError("摄像头列表缺少有效的朝向或尺寸")
        if len(entries) != len(j["cameras"]):
            print(f"⚠ {mid} 摄像头共 {len(entries)} 条，去重并跳过无效项后保留 {len(j['cameras'])} 条")
    audio = audio_profile(v.get("audio"))
    audio.update(audio_profile(j.get("audio")))
    j["audio"] = audio
    return j


def import_power(pkg, prof, out, staging, dry_run=False):
    """只按固定名称取资源。具体帧和 desc.txt 由管家加载机型库时统一校验。"""
    # 同型号只补参数时继续使用已经导入的原件，不能跨型号沿用。
    assets = {}
    mid = prof.get("id", "")
    if re.fullmatch(r"[\w.-]+", mid):
        try:
            with open(os.path.join(out, "models", mid + ".json"), encoding="utf-8") as f:
                old = json.load(f)
            def identity(m):
                v = m.get("values") or {}
                return tuple(str(v.get(k) or "").strip().casefold() for k in ("brand", "model"))
            if all(identity(prof)) and identity(prof) == identity(old):
                for name, key in (old.get("powerFiles") or {}).items():
                    if name in POWER_NAMES and isinstance(key, str) and re.fullmatch("[0-9a-f]{64}", key):
                        assets[name] = key
        except (OSError, ValueError, AttributeError):
            pass
    for name in POWER_NAMES:
        data = next((pkg.files[d + name] for d in POWER_DIRS if d + name in pkg.files), None)
        if data is None:
            continue
        if len(data) > 64 << 20 or not zipfile.is_zipfile(io.BytesIO(data)):
            print(f"⚠ {name} 无效或过大，跳过动画")
            continue
        key = hashlib.sha256(data).hexdigest()
        if dry_run:
            assets[name] = key
            continue
        staged = os.path.join(staging, key + ".zip")
        if not os.path.exists(staged):
            with open(staged, "xb") as temp:
                temp.write(data)
                temp.flush()
                os.fsync(temp.fileno())
        assets[name] = key
    if assets:
        prof["powerFiles"] = assets
        print("  机型动画文件：" + "、".join(assets))


def convert(path, tac_db, host_gpu, host_cpus, loose=False, pkg=None):
    pkg = pkg or Pkg(path)
    if pkg.kind == "model-json":
        return normalize_model_json(pkg.model_json, host_gpu, path), None
    loose = loose or pkg.kind == "loose"
    props = parse_props(pkg.text("props.txt") or pkg.text("adb_debug.prop"))
    if not props.get("ro.product.model"):   # 没有 props.txt（兜底单文件）→ 从 device_info.json 的 prop.Build.* 抽
        for k, v in di_build_props(pkg).items():
            props.setdefault(k, v)
    di = pkg.text("device_info.json")
    for k in ("ro.product.brand", "ro.product.model", "ro.product.manufacturer", "ro.product.device", "ro.build.fingerprint",
              "ro.build.version.release", "ro.soc.model", "ro.soc.manufacturer", "ro.board.platform", "ro.product.marketname"):
        if not props.get(k):
            m = re.search(r'"' + re.escape(k) + r'"\s*:\s*"([^"]*)"', di)
            if m:
                props[k] = m.group(1).replace("\\/", "/")
    rel = props.get("ro.build.version.release") or str(pkg.cfg.get("android_version", ""))
    model, brand = props.get("ro.product.model", ""), props.get("ro.product.brand", "")
    if not (model and brand and rel):
        raise SystemExit(f"{path}：缺型号 / 品牌 / 安卓版本，不像完整的机型包")
    gpu = gpu_of(pkg, props)
    family = re.sub(r"\s+M[CP]\d+$", "", gpu).replace(" (TM)", "")
    tree = cpu_tree(pkg)
    if tree:
        tree = fit_tree_to_host(tree, host_cpus)   # 核数 > 板子的（Tensor G3 / Exynos 等）缩到板子核数，才能挂树（踩坑 #147）
    parts, midrs = cpu_parts_from(tree, pkg.text("cpuinfo") or pkg.text("proc/cpuinfo"))
    disp = display_of(pkg)
    krel, kbuild = kernel_of(pkg)
    sbytes, sgb = storage_of(pkg)
    mid = slug(f"{brand}-{model}")
    if not disp.get("dpi") and mid in DPI_FALLBACK:   # 采集包 dpi 不可信（放大显示录的）时用出厂默认兜底
        disp["dpi"] = DPI_FALLBACK[mid]
    v9 = sorted({PART_NAMES.get((m >> 4) & 0xfff, hex((m >> 4) & 0xfff)) for m in midrs if (m >> 4) & 0xfff in ARMV9_PARTS})
    tok = re.compile(r"(^|\s)" + re.escape(model.upper()) + r"($|\s)")   # TAC 库的键是「品牌 机型名 型号代码」
    tac_key = next((k for k in tac_db if tok.search(k.upper())), None)
    values = {k: v for k, v in {
        "brand": brand, "manufacturer": props.get("ro.product.manufacturer") or brand, "model": model,
        "marketName": props.get("ro.product.marketname") or props.get("ro.product.vendor.marketname") or model,
        "device": props.get("ro.product.device"), "socModel": props.get("ro.soc.model"), "socManufacturer": props.get("ro.soc.manufacturer"),
        "cpuParts": parts or None, "cpuMaxFreq": max_freqs(tree, len(midrs)) if midrs else None,
        "memTotal": mem_gb(pkg.text("meminfo") or pkg.text("proc/meminfo")),
        "resolution": {"w": disp["w"], "h": disp["h"]} if disp.get("w") else None, "dpi": disp.get("dpi"),
        "refreshRate": disp.get("refresh"), "touchPoints": 10, "boardPlatform": props.get("ro.board.platform"),
        "kernelRelease": krel or None, "kernelBuild": kbuild or None, "storageTotal": sgb or None,
    }.items() if v not in (None, "", [])}
    animation = device_info(pkg).get("powerAnimation")
    if isinstance(animation, dict):
        values["powerAnimation"] = animation
    prof = {
        "id": mid, "schema": 1, "verified": False,
        "verifyNote": f"导入自{'我们采集的' if pkg.kind == 'ours' else '魔云腾'}机型包 {os.path.basename(path)}（真机安卓 {rel} 数据）；显卡 {gpu or '未知'}",
        "gpuFamily": family or "unknown", "market": "CN" if re.search(r"CN|cn_|_cn|china", props.get("ro.build.fingerprint", "") + props.get("ro.product.locale", "") + props.get("ro.product.mod_device", "")) else "GLOBAL",
        "tier": "consistent" if family == host_gpu else "disguised",
        "local": True, "source": pkg.kind,
        "values": values, "androidVersions": [int(rel)] if rel.isdigit() else [],
    }
    gi = gpu_info(pkg, props)
    if prof["tier"] == "disguised" and not gi:
        if loose:   # 兜底导入：没有真机显卡字符串 → 不伪装显卡，按板子 Mali 当一致档，面板标注
            prof["tier"] = "consistent"; prof["gpuFamily"] = host_gpu
            prof["verifyNote"] += "；⚠兜底：缺真机显卡字符串，显卡按板子处理（App 看到的是板子 Mali）"
        else:
            raise SystemExit(f"{path}：伪装档要真机的显卡字符串（显卡名 / 版本 / 扩展列表），这个包没录（魔云腾旧格式包），不导入")
    if gi:
        prof["gpu"] = gi
    if props.get("ro.hardware"):
        prof["hardware"] = props["ro.hardware"]
    if tac_key:
        prof["imeiTacs"] = tac_db[tac_key][:8]
    if v9:
        prof["cpuMismatch"] = f"CPU 是 {'/'.join(v9)}（ARMv9），板子 RK3588 是上一代的 A76 / A55：指令集伪装不了，深度检测会看出来"
    if props.get("ro.build.fingerprint"):
        prof["fingerprints"] = {rel: props["ro.build.fingerprint"]}
    if sbytes:
        prof["dataBytes"] = sbytes
    sens = sensors_of(pkg)
    if sens:
        prof["sensors"] = sens
    # 基带版本、电话模块名（gsm.*，开机后由管家设）；板子名、bootloader、基带平台（ro.*，开机参数）
    rp = {k: props[k] for k in ("gsm.version.baseband", "gsm.version.ril-impl") if props.get(k)}
    if rp:
        prof["radioProps"] = rp
    bpr = {k: props[k] for k in ("ro.product.board", "ro.bootloader", "ro.baseband", "ro.boot.baseband", "ro.boot.bootloader")
           if props.get(k) and re.match(r"^[\w.\-]{1,64}$", props[k])}
    if bpr:
        prof["boardProps"] = bpr
    prof["audio"] = audio_of(pkg)
    cams = cameras_of(pkg)
    if cams:
        prof["cameras"] = cams
    cods = codecs_of(pkg)
    if cods:
        prof["codecs"] = cods
    feats = features_of(pkg)
    if feats:
        prof["features"] = feats
    slibs = syslibs_of(pkg)
    if slibs:
        prof["systemLibs"] = slibs
    bp = scrub_eng_build_props(build_props_from(pkg, props))
    if bp:
        prof["buildProps"] = {rel: bp}
    cpu = None
    if tree and len(midrs) == host_cpus:
        cpu = {"name": mid, "soc": props.get("ro.soc.model", ""), "source": prof["verifyNote"], **tree}
        prof["cpuTree"] = mid
    return prof, cpu



def publish_json(path, obj, replace=False):
    """No-clobber publish. A reader sees either no file or a complete file."""
    folder = os.path.dirname(path)
    os.makedirs(folder, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=folder, delete=False) as tmp:
        try:
            tmp.write((json.dumps(obj, ensure_ascii=False, indent=2, allow_nan=False) + "\n").encode())
            tmp.flush()
            os.fsync(tmp.fileno())
            tmp.close()
            if replace:
                os.replace(tmp.name, path)
            elif os.name == "nt":  # rename on Windows refuses an existing destination
                os.rename(tmp.name, path)
            else:
                os.link(tmp.name, path)
        finally:
            if os.path.exists(tmp.name):
                os.unlink(tmp.name)


def existing_json(path):
    if not os.path.lexists(path):
        return None
    if os.path.islink(path):
        raise ValueError("档案路径不能为符号链接")
    with open(path, encoding="utf-8") as f:
        return json.load(f)


def publish_power(out, staging, prof, created):
    folder = os.path.join(out, "power")
    for key in set((prof.get("powerFiles") or {}).values()):
        if not isinstance(key, str) or not re.fullmatch("[0-9a-f]{64}", key):
            raise ValueError("动画引用无效")
        src = os.path.join(staging, key + ".zip")
        if not os.path.isfile(src):
            continue  # existing reference, no replacement supplied
        os.makedirs(folder, exist_ok=True)
        dest = os.path.join(folder, key + ".zip")
        try:
            identity = os.stat(src)
            if os.name == "nt":
                os.rename(src, dest)  # refuses to overwrite on Windows
            else:
                os.link(src, dest)
            created.append((identity, dest))
        except FileExistsError:
            with open(dest, "rb") as f:
                if hashlib.sha256(f.read()).hexdigest() != key:
                    raise ValueError("已有动画校验失败，保留原件")


def publish_models(a, groups, staging):
    for mid, group in sorted(groups.items()):
        prof, cpu, _ = group[0]
        created = []
        dest = os.path.join(a.out, "models", mid + ".json")
        try:
            if any((p, c) != (prof, cpu) for p, c, _ in group):
                raise ValueError("同批机型 ID 冲突，请分开导入或指定不同 ID")
            if cpu:
                digest = hashlib.sha256(json.dumps(cpu, sort_keys=True).encode()).hexdigest()
                prof["cpuTree"] = "cpu-" + digest
                cpu["name"] = prof["cpuTree"]
            old = existing_json(dest)
            changed = old is not None and old != prof
            if mid in a.protected and old != prof:
                raise ValueError("已有实例使用此档案，请另用新 ID")
            if changed and not a.replace and not a.dry_run:
                raise ValueError("同 ID 内容不同，保留原件。可预览后明确更新或指定新 ID")
            if changed and (prof.get("q1Validation") or {}).get("blocked"):
                raise ValueError("校验未通过，不能替换已有档案")
            if changed:
                for _, _, row in group:
                    row["changes"] = sorted(k for k in set(prof) | set(old) if prof.get(k) != old.get(k))
            if not a.dry_run:
                if cpu:
                    tree = os.path.join(a.out, "cpu", prof["cpuTree"] + ".json")
                    existing = existing_json(tree)
                    if existing is None:
                        publish_json(tree, cpu)
                    elif existing != cpu:
                        raise ValueError("CPU 模板校验失败")
                if changed:
                    revision = hashlib.sha256(json.dumps(old, sort_keys=True).encode()).hexdigest()
                    saved = os.path.join(a.out, "revisions", revision + ".json")
                    if not os.path.isfile(saved):
                        publish_json(saved, old)
                    if existing_json(saved) != old or existing_json(dest) != old:
                        raise ValueError("原件变化，停止覆盖")
                publish_power(a.out, staging, prof, created)
                if changed:
                    publish_json(dest, prof, replace=True)
                elif old is None:
                    publish_json(dest, prof)
            for i, (_, _, row) in enumerate(group):
                row["state"] = ("unchanged" if i or old == prof else
                                "preview" if a.dry_run else "updated" if changed else "imported")
        except (OSError, ValueError) as exc:
            for identity, path in created:
                if os.path.exists(path) and os.path.samestat(identity, os.stat(path)):
                    os.unlink(path)
            print(f"✗ {mid}：{exc}")
            for _, _, row in group:
                row.update(state="rejected", error=str(exc))

def main():
    import argparse
    ap = argparse.ArgumentParser(description="导入机型包到本地机型库")
    ap.add_argument("pkgs", nargs="+", help="机型包 zip，或已经解开的目录")
    ap.add_argument("--out", default="/mmc/pp-data/models")
    ap.add_argument("--tac", default="", help="TAC 库（型号 → IMEI 前 8 位），默认找 <out>/../tac_by_model.json、/mmc/mytTemp/resource/imei/tac_by_model.json")
    ap.add_argument("--host-gpu", default="Mali-G610")
    ap.add_argument("--host-cpus", type=int, default=os.cpu_count() or 8)
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--loose", action="store_true", help="兜底导入：缺字段按板子默认补、尽量成一个能用的机型档，不轻易拒绝")
    ap.add_argument("--replace", action="store_true", help="明确更新本地同 ID 档案并保留旧版")
    ap.add_argument("--protected", action="append", default=[], help="已有实例正在使用的档案")
    ap.add_argument("--result-json", help="按输入文件输出导入结果")
    a = ap.parse_args()
    if not a.dry_run:
        os.makedirs(a.out, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=None if a.dry_run else a.out) as staging:
        import_batch(a, staging)


def import_batch(a, staging):
    groups, results = {}, []
    tp = a.tac or next((p for p in (os.path.join(os.path.dirname(a.out.rstrip("/")), "tac_by_model.json"), "/mmc/mytTemp/resource/imei/tac_by_model.json") if os.path.exists(p)), "")
    tac = json.load(open(tp)) if tp else {}
    for p in a.pkgs:
        row = {"file": os.path.basename(p), "state": "rejected"}
        results.append(row)
        try:
            pkg = Pkg(p)
            prof, cpu = convert(p, tac, a.host_gpu, a.host_cpus, a.loose, pkg)
            reconcile_hardware(prof, prof.get("values") or {})
            gms_power(pkg, prof)
            hardware_report(prof)
            show_q1(prof, a.host_gpu)
            import_power(pkg, prof, a.out, staging, a.dry_run)
        except (OSError, SystemExit, zipfile.BadZipFile, KeyError, ValueError, TypeError, OverflowError) as e:
            row["error"] = str(e)
            print(f"✗ {os.path.basename(p.rstrip('/'))}：{e}"); continue
        bp = next(iter(prof.get("buildProps", {}).values()), {})
        mkt = (prof.get("values") or {}).get("marketName", "") or (prof.get("values") or {}).get("model", "")
        fallback = "⚠兜底" if "兜底" in prof.get("verifyNote", "") else ""
        print(f"{'✓' if prof.get('tier') == 'consistent' else '·'} {prof['id']:<26} {mkt[:22]:<22} 安卓{prof.get('androidVersions', [])}"
              f" {prof.get('gpuFamily', '?'):<22} {prof.get('tier', '?'):<10} CPU目录={'有' if cpu else '无'} TAC={len(prof.get('imeiTacs', []))} 分区属性={len(bp)}"
              + (" ⚠CPU不同代" if prof.get("cpuMismatch") else "") + (" " + fallback if fallback else ""))
        if len(prof.get("cameras") or []) > 32:
            print(f"⚠ {prof['id']} 镜头数量超过 32，启动时只会保留基础前后摄")
        row.update(id=prof["id"], targets=store_targets(prof),
                   blocked=(prof.get("q1Validation") or {}).get("blocked", []))
        groups.setdefault(prof["id"], []).append((prof, cpu, row))
    publish_models(a, groups, staging)
    if a.result_json:
        publish_json(a.result_json, results)
    if all(r["state"] == "rejected" for r in results):
        raise SystemExit(2)


if __name__ == "__main__":
    main()
