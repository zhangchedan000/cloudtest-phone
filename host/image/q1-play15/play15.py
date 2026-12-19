#!/usr/bin/env python3
"""Q1 Android 15 Play image. Only process the two pinned system apps."""
import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import tempfile

TAG = "prism-redroid-mali:15-gms-wifi-tel-apps"
BASE = "sha256:1ea5f1be6501b36b700ed9c8d65703bbac61a73781a23bd7ad759ce106b8879d"
REFERENCE = "sha256:3004e024a355815d554350324a820ad14b5ba3071cc09551fc1ede7a8c5b9725"
MANIFEST = "3d5a2cd99c4f57eb0908a60bdd9406131da93554d29d4ee98e74744297c59f4f"
ROOT = Path("system/product/priv-app")
APPS = ("GmsCore", "Phonesky")
CONTEXT = b"u:object_r:system_file:s0"
LABELS = {"prism.playrefresh": "2026-12-19", "prism.q1.playpreopt": "20261219",
          "prism.q1.playmaps": "264934035"}


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def manifest():
    data = Path(__file__).with_name("files.sha256").read_bytes().replace(b"\r\n", b"\n")
    require(hashlib.sha256(data).hexdigest() == MANIFEST, "unexpected files.sha256")
    files = {Path(name): h for h, name in (s.split() for s in data.decode().splitlines())}
    require(len(files) == 39, "incomplete file list")
    return files


def digest(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def verify_files(directory, files, system=False):
    """The private input directory and the mounted app trees must be exact sets."""
    found = set()
    require(directory.is_dir() and not directory.is_symlink(), str(directory))
    for app in APPS:
        root = directory / app
        require(root.is_dir() and not root.is_symlink(), str(root))
        for path in [root, *root.rglob("*")]:
            name = path.relative_to(directory)
            require(not path.is_symlink(), f"symlink {name}")
            if path.is_dir():
                require(any(name in f.parents for f in files), f"extra directory {name}")
            else:
                require(name in files and path.is_file(), f"unexpected file {name}")
                require(digest(path) == files[name], f"digest {name}")
                found.add(name)
            if system:
                info = path.stat()
                mode = 0o755 if path.is_dir() else 0o644
                require(info.st_uid == info.st_gid == 0 and stat.S_IMODE(info.st_mode) == mode,
                        f"metadata {name}")
                require(os.getxattr(path, "security.selinux").rstrip(b"\0") == CONTEXT,
                        f"SELinux {name}")
    require(found == set(files), f"missing {set(files) - found}")


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=300).strip()


def inspect(image):
    return json.loads(docker("image", "inspect", image))[0]


@contextmanager
def mounted(image):
    # Start only Alpine sleep, with no Android init, network or phone volumes.
    with tempfile.TemporaryDirectory(dir="/mmc/pp-build") as tmp:
        shutil.copy("/bin/busybox", Path(tmp) / "busybox")
        shutil.copy("/lib/ld-musl-aarch64.so.1", Path(tmp) / "ld")
        cid = docker("run", "-d", "--network", "none", "--entrypoint", "/mnt/ld",
                     "-v", tmp + ":/mnt:ro", image, "/mnt/busybox", "sleep", "600")
        try:
            c = json.loads(docker("inspect", cid))[0]
            pid = c["State"]["Pid"]
            require(c["Image"] == image and c["State"]["Running"] and pid > 1, "mount failed")
            yield cid, Path("/proc") / str(pid) / "root" / ROOT
        finally:
            docker("rm", "-f", cid)


def copy_files(src, dst, files):
    for name, h in files.items():
        path = dst / name
        path.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(src / name, path)
        path.chmod(0o644)
        require(digest(path) == h, f"copy changed {name}")


def verify_image(image, files, output=None):
    info = inspect(image)
    if info["Id"] != REFERENCE:
        check_parent(inspect(BASE), info)
    with mounted(info["Id"]) as (_, root):
        verify_files(root, files, system=True)
        if output is not None:
            output.mkdir(mode=0o700)
            copy_files(root, output, files)
            verify_files(output, files)
    print("verified", info["Id"], len(files), "files")


def check_parent(base, result):
    require(base["Id"] == BASE and result["RootFS"]["Layers"][:-1] == base["RootFS"]["Layers"],
            "wrong base image")
    src, dst = base["Config"], result["Config"]
    for key in ("Entrypoint", "Env", "User", "Volumes", "WorkingDir", "Healthcheck"):
        require(src.get(key) == dst.get(key), f"changed {key}")
    require(not dst.get("Cmd") and dst["Labels"] == {**src["Labels"], **LABELS}, "config")


def check_scope(path, files):
    allowed = [ROOT / f for f in files]
    require(path in allowed or any(path in f.parents for f in allowed), f"outside scope {path}")


def build(directory, files):
    verify_files(directory, files)
    base = inspect(BASE)
    require(base["Id"] == BASE and base["GraphDriver"]["Name"] == "overlay2", "base")
    with mounted(BASE) as (cid, root):
        for app in APPS:
            d = root / app
            require(not d.is_symlink() and {x.name for x in d.iterdir()} == {app + ".apk", "oat"},
                    f"factory layout {app}")
            # Keep matching paths for overlay copy-up. Reject unknown factory artifacts.
            for x in d.rglob("*"):
                require(not x.is_symlink(), str(x))
                check_scope(ROOT / x.relative_to(root), files)
        copy_files(directory, root, files)
        verify_files(root, files)
        for line in docker("diff", cid).splitlines():
            require(line.startswith(("C /", "A /")), line)
            check_scope(Path(line[3:]), files)
        changes = ["-c", "ENTRYPOINT " + json.dumps(base["Config"]["Entrypoint"]), "-c", "CMD []"]
        for k, v in LABELS.items():
            changes.extend(["-c", f'LABEL {k}="{v}"'])
        image = docker("commit", *changes, cid)
    result = inspect(image)
    check_parent(base, result)
    upper = Path(result["GraphDriver"]["Data"]["UpperDir"])
    require(upper.parent.parent == Path("/mmc/overlay2") and upper.name == "diff"
            and upper != Path(base["GraphDriver"]["Data"]["UpperDir"]), "unexpected layer")
    # Like label-top-layer.sh, label only this new layer, never a shared lower layer.
    for path in upper.rglob("*"):
        check_scope(path.relative_to(upper), files)
        require(not path.is_symlink() and (path.is_file() or path.is_dir()), str(path))
        os.setxattr(path, "security.selinux", CONTEXT + b"\0")
    verify_image(image, files)
    candidate = TAG + "-play-" + image.split(":")[1][:16]
    docker("tag", image, candidate)
    print("candidate", candidate, "default tag unchanged")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("verify").add_argument("--image", default=TAG)
    for action in ("export", "build"):
        sub.add_parser(action).add_argument("directory", type=Path)
    args = parser.parse_args()
    files = manifest()
    os.umask(0o022)
    if args.command == "verify":
        verify_image(args.image, files)
    elif args.command == "export":
        verify_image(REFERENCE, files, args.directory)
    else:
        build(args.directory, files)


if __name__ == "__main__":
    main()
