"""Q1 V2. Inspect the two store image IDs without starting phones or applying patches."""
import hashlib
import json
from pathlib import Path
import re
import subprocess
import tempfile

from store_bundle import inventory, sha

# #261 deployed, packaged ELF files. The unprocessed build tree differs.
CODEC = {
    "bin/hw/android.hardware.media.c2@1.1-service": "f9288dcf73b32a50d2fdb4cdbf40d37080a987ebdcf078f6555fc5da34c1a08c",
    "lib64/libcodec2_rk_store.so": "ddfb53c7cbebde51ec300fd9f3fb34e1ef8a31f2a952227e9aebd9be2f31364d",
    "lib64/libcodec2_rk_component.so": "1c84b6decca524ed274f568d1bc6c3c231091eca3c177af100b3b44d68bd8c32",
}


def verify_codec(actual):
    return "matched-261" if actual == CODEC else "review-required"


def inspect_codec(image):
    cid = subprocess.check_output(["docker", "create", image, "/system/bin/sh"], text=True).strip()
    if not re.fullmatch("[a-f0-9]{64}", cid):
        raise RuntimeError("无法确认临时容器身份")
    try:
        with tempfile.TemporaryDirectory() as d:
            actual = {}
            for path in CODEC:
                local = Path(d) / Path(path).name
                subprocess.run(["docker", "cp", cid + ":/vendor/" + path, str(local)], check=True)
                if local.is_symlink() or not local.is_file():
                    raise ValueError("组件类型与基线不符")
                actual[path] = sha(local)
            return {"files": actual, "status": verify_codec(actual)}
    finally:
        subprocess.run(["docker", "rm", "-v", cid], stdout=subprocess.DEVNULL, check=True)


def host_info():
    kmod = Path("/opt/prism-phone/kmod")
    kernel = Path("/proc/version").read_text().strip()
    modules = {}
    for name in ("wlan", "pp_uts", "pp_mnt", "pp_binder", "pp_evtime"):
        path = kmod / (name + ".ko")
        modules[name] = {"loaded": (Path("/sys/module") / name).exists(),
                         "sha256": sha(path) if path.is_file() else None}
    logs = {f.name: sha(f) for f in Path("/mmc/pp-build").glob("*.log")
            if f.is_file() and not f.is_symlink()}
    return {"kernel": hashlib.sha256(kernel.encode()).hexdigest(),
            "kernelMatch": (kmod / "kernel.txt").read_text().strip() == kernel,
            "modules": modules, "history": logs}


def check():
    report = host_info()
    report["images"] = inventory()
    for image in report["images"].values():
        image["codec"] = inspect_codec(image["id"])
    report["ready"] = (report["kernelMatch"]
                       and all(m["loaded"] and m["sha256"] for m in report["modules"].values())
                       and all(i["codec"]["status"] == "matched-261" for i in report["images"].values()))
    return report


if __name__ == "__main__":
    result = check()
    print(json.dumps(result, ensure_ascii=False, indent=2))
    raise SystemExit(0 if result["ready"] else 2)
