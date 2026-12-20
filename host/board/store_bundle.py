"""Q1 store-only transfer. Never replace a tag with a different image ID."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess as sp
import tarfile
import tempfile

TAGS = [f"prism-redroid-mali:{v}-gms-wifi-tel-apps" for v in (15, 16)]
ARCHIVE = "android-images.tar.gz"
LIST = "android-images.list"
INDEX = "store-v2.json"
FILES = (ARCHIVE, LIST, INDEX, "mihomo-arm64.gz", "pp-rootcanal-arm64-bundle.tgz")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def sha(path):
    h = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(4 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def inventory():
    result = {}
    for tag in TAGS:
        d = json.loads(sp.check_output(["docker", "image", "inspect", tag]))[0]
        labels = d["Config"].get("Labels") or {}
        require(labels.get("prism.selinux") == "20", tag + " 需要先验证 SELinux 版本")
        result[tag] = dict(id=d["Id"], layers=len(d["RootFS"]["Layers"]),
                           components={k: v for k, v in labels.items() if k.startswith("prism.")})
    return result


def archive_ids(path):
    configs = {}
    manifest = None
    with tarfile.open(path, "r|gz", bufsize=1 << 20) as tar:
        for item in tar:
            name = item.name.removeprefix("./")
            if not item.isfile() or item.size > 4 << 20:
                continue
            if name == "manifest.json":
                require(manifest is None, "重复 manifest")
                manifest = json.load(tar.extractfile(item))
            elif name.startswith("blobs/sha256/") or name.endswith(".json"):
                raw = tar.extractfile(item).read()
                if raw.lstrip().startswith(b"{") and b'"rootfs"' in raw:
                    configs[name] = "sha256:" + hashlib.sha256(raw).hexdigest()
    require(manifest, "归档缺少 manifest")
    result = {}
    for entry in manifest:
        for tag in entry.get("RepoTags") or []:
            require(tag in TAGS and tag not in result, "归档含目标外标签或重复标签")
            result[tag] = configs[entry["Config"].removeprefix("./")]
    return result


def check_ids(actual, expected):
    require(set(expected) == set(TAGS), "需要两套商店镜像")
    require(actual == {k: v["id"] for k, v in expected.items()}, "镜像 ID 与清单不一致")


def check(folder):
    hashes = {}
    for line in (folder / "MANIFEST.txt").read_text().splitlines():
        if line.startswith("#"):
            continue
        digest, name = line.split()
        require(name in FILES and name not in hashes, "清单项目异常")
        require(sha(folder / name) == digest, name + " 校验失败")
        hashes[name] = digest
    require(all(k in hashes for k in FILES[:3]), "历史包或清单不完整，请重新导出")
    require(all(not (folder / k).exists() or k in hashes for k in FILES), "发现未登记的附件")
    require((folder / LIST).read_text().splitlines() == TAGS, "镜像列表不完整")
    meta = json.loads((folder / INDEX).read_text())
    require(meta["format"] == 2, "版本不支持")
    check_ids(archive_ids(folder / ARCHIVE), meta["images"])
    return meta["images"]


def plan(expected):
    tags = sp.check_output(["docker", "image", "ls", "--no-trunc", "--format",
                            "{{.Repository}}:{{.Tag}} {{.ID}}"], text=True)
    current = dict(x.split() for x in tags.splitlines() if x)
    require(all(k not in current or current[k] == v["id"] for k, v in expected.items()),
            "目标板存在同名不同 ID 镜像，未覆盖")
    return any(k not in current for k in expected)


def transfer(folder, load):
    expected = check(folder)
    needed = plan(expected)
    if load and needed:
        # Docker accepts gzip archives directly. No pipeline can obscure a failed import.
        sp.run(["docker", "load", "-i", str(folder / ARCHIVE)], check=True)
        require(not plan(expected), "导入后缺少目标镜像")
    print("需导入" if needed and not load else "镜像一致")


def export(parent, extras):
    parent.mkdir(parents=True, exist_ok=True)
    require(shutil.disk_usage(parent).free > 30 * 1024**3, "磁盘余量不足 30 GiB")
    images = inventory()
    folder = Path(tempfile.mkdtemp(prefix="store-v2-", dir=parent))
    print("候选目录", folder, flush=True)
    (folder / LIST).write_text("\n".join(TAGS) + "\n")
    meta = dict(format=2, images=images, kernel=Path("/proc/version").read_text().strip(),
                agent=sp.check_output(["/opt/prism-phone/prism-phone-agent", "-version"], text=True).strip(),
                exporter=sha(Path(__file__)))
    (folder / INDEX).write_text(json.dumps(meta, sort_keys=True, indent=2))
    with (folder / ARCHIVE).open("xb") as out:
        with sp.Popen(["docker", "save", *TAGS], stdout=sp.PIPE) as proc:
            try:
                sp.run(["pigz", "-1", "-p", "3"], stdin=proc.stdout, stdout=out, check=True)
            finally:
                proc.stdout.close()
            require(proc.wait() == 0, "导出失败")
    require(images == inventory(), "导出期间镜像改变")
    for name in FILES[3:]:
        if (extras / name).is_file():
            shutil.copyfile(extras / name, folder / name)
    (folder / "MANIFEST.txt").write_text("".join(
        sha(folder / name) + "  " + name + "\n" for name in FILES if (folder / name).is_file()))
    check(folder)
    print("归档和镜像配置校验完成，待隔离恢复验证", folder)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("show", "export", "verify", "plan", "load", "installed"))
    parser.add_argument("directory", type=Path, nargs="?", default=Path("/mmc/pp-dist"))
    parser.add_argument("--extras", type=Path, default=Path("/mmc/pp-dist"))
    args = parser.parse_args()
    if args.action == "export":
        export(args.directory, args.extras)
    elif args.action == "show":
        print(json.dumps(inventory(), indent=2))
    elif args.action == "verify":
        check(args.directory)
        print("归档与清单一致")
    elif args.action == "installed":
        check_ids({k: v["id"] for k, v in inventory().items()},
                  json.loads((args.directory / INDEX).read_text())["images"])
    else:
        transfer(args.directory, args.action == "load")
