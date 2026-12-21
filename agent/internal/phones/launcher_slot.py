"""First boot only. Keep all existing Launcher3 rows and user choices."""
import ctypes
import hashlib
import os
import re
import sqlite3
import stat
import sys
import time
import xml.etree.ElementTree as ET
from pathlib import Path

PREF = Path("shared_prefs/com.android.launcher3.prefs.xml")
FLAG = "pref_add_icon_to_home"


def stage_browser(db, count, component):
    if not 3 <= count <= 20:
        return "limited"
    if db.execute("SELECT 1 FROM sqlite_master WHERE type='trigger'").fetchone():
        return "limited"
    items = list(db.execute("SELECT container,screen,cellX,spanX,profileId,intent FROM favorites"))
    if not items or {row[4] for row in items} != {0}:
        return "limited"
    dock = [r for r in items if r[0] == -101]
    if not dock or any(r[3] != 1 or r[1] != r[2] or not 0 <= r[1] < count for r in dock):
        return "limited"
    if len({r[1] for r in dock}) != len(dock):
        return "limited"
    if any("com.android.chrome/" in (r[5] or "") for r in items):
        return "skip"
    free = set(range(count)) - {r[1] for r in dock}
    if not free:
        return "limited"
    if not re.fullmatch(r"com\.android\.chrome/[A-Za-z0-9_$.]+", component):
        return "missing"
    slot = min(free, key=lambda x: (abs(x - count // 2), x))
    intent = ("#Intent;action=android.intent.action.MAIN;category=android.intent.category.LAUNCHER;"
              "launchFlags=0x10200000;package=com.android.chrome;component=" + component + ";end")
    db.execute("""INSERT INTO favorites
        (_id,title,intent,container,screen,cellX,cellY,spanX,spanY,itemType,profileId,rank,modified)
        SELECT max(_id)+1,'Chrome',?,-101,?,?,0,1,1,0,0,?,? FROM favorites""",
               (intent, slot, slot, slot, int(time.time()*1000)))
    return "changed"


PENDING = Path("files/.pp-home-v21")
BACKUP = PREF.with_suffix(".xml.bak")
TMP = PREF.with_suffix(".xml.pp-new")


def fingerprint(raw, rows):
    return hashlib.sha256(raw + b"\0" + repr(rows).encode()).hexdigest()


def write_new(path, data):
    with path.open("xb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())


def unchanged(raw):
    return (not os.path.lexists(BACKUP) and not PREF.is_symlink()
            and PREF.stat().st_nlink == 1 and PREF.read_bytes() == raw)


WAITING = PENDING.with_suffix(".waiting")
LIBC = ctypes.CDLL(None, use_errno=True) if sys.platform == "linux" else None


def sync_parent(path):
    if LIBC is None:
        return
    fd = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def atomic_rename(a, b, flags):
    # Atomic exchange leaves the displaced file available for verification
    # and rollback. Never fall back to a blind overwrite on the board.
    if LIBC is None:
        raise OSError("atomic exchange unavailable")
    args = (-100, os.fsencode(a), -100, os.fsencode(b), flags)  # AT_FDCWD
    if hasattr(LIBC, "renameat2"):
        rc = LIBC.renameat2(*args)
    else:
        # musl on Q1 does not export the renameat2 wrapper.
        nr = {"aarch64": 276, "x86_64": 316}.get(os.uname().machine)
        if nr is None:
            raise OSError("atomic exchange unavailable")
        rc = LIBC.syscall(nr, *args)
    if rc != 0:
        raise OSError(ctypes.get_errno(), "atomic preference exchange failed")


def exchange(a, b):
    atomic_rename(a, b, 2)  # RENAME_EXCHANGE


def publish(path, data):
    scratch = path.with_name(path.name + "." + os.urandom(12).hex())
    try:
        write_new(scratch, data)
        if scratch.read_bytes() != data:
            raise OSError("incomplete launcher write")
        # Publish only fully written files, never replace a competing file.
        atomic_rename(scratch, path, 1)  # RENAME_NOREPLACE
    finally:
        scratch.unlink(missing_ok=True)
    sync_parent(path)


def regular(path):
    return not path.is_symlink() and path.is_file() and path.stat().st_nlink == 1


def initialize(component, fresh=True):
    if fresh and not os.path.lexists(PENDING) and not os.path.lexists(WAITING):
        WAITING.parent.mkdir(exist_ok=True)
        WAITING.touch(exist_ok=False)
        sync_parent(WAITING)
    waiting = regular(WAITING) and WAITING.stat().st_size == 0
    status = initialize_locked(component, waiting)
    if waiting and (PENDING.exists() or status != "busy"):
        WAITING.unlink(missing_ok=True)
    return status


def initialize_locked(component, fresh):
    # Only a first boot can create the journal. After an interruption
    # require the same workspace, including the user's preferences.
    retry = os.path.lexists(PENDING)
    if not fresh and not retry:
        return "skip"
    if (not PREF.is_file() or PREF.is_symlink() or PREF.stat().st_nlink != 1
            or PREF.stat().st_size > 1048576 or os.path.lexists(BACKUP)):
        return "busy"
    raw = PREF.read_bytes()
    xml = ET.fromstring(raw)
    if xml.tag != "map" or raw.count(b"</map>") != 1:
        return "limited"
    values = {v.get("name"): v.get("value", v.text) for v in xml}
    filename = values.get("migration_src_db_file", "") or ""
    count = int(values.get("migration_src_hotseat_count", "0"))
    if not re.fullmatch(r"launcher[\w-]*\.db", filename) or not 3 <= count <= 20:
        return "limited"
    path = Path("databases") / filename
    if not path.exists():
        return "busy"
    if not regular(path):
        return "limited"
    new = raw if FLAG in values else raw.replace(
        b"</map>", b'    <boolean name="pref_add_icon_to_home" value="true" />\n</map>')
    db = sqlite3.connect("file:" + str(path) + "?mode=rw", uri=True, timeout=1)
    staged = installed = False
    try:
        db.execute("PRAGMA trusted_schema=OFF")
        db.execute("BEGIN IMMEDIATE")
        rows = list(db.execute("SELECT * FROM favorites ORDER BY _id"))
        before = fingerprint(raw, rows)
        if retry:
            if not regular(PENDING) or PENDING.stat().st_size > 256:
                return "conflict"
            saved = PENDING.read_text().splitlines()
            if len(saved) not in (2, 3) or not all(re.fullmatch(r"[a-f0-9]{64}", v) for v in saved):
                return "conflict"
            if os.path.lexists(TMP):
                if not regular(TMP) or TMP.stat().st_size > 1048704:
                    return "busy"
                previous = TMP.read_bytes()
                if previous == new or (len(saved) == 3 and hashlib.sha256(previous).hexdigest() == saved[2]):
                    TMP.unlink()
                else:
                    # No proof of ownership. Leave both files intact.
                    return "conflict"
            if before not in saved[:2]:
                icons = list(db.execute("SELECT intent FROM favorites WHERE profileId=0"))
                complete = FLAG in values and any("com.android.chrome/" in (i or "") for i, in icons)
                if not unchanged(raw):
                    return "conflict"
                PENDING.unlink()
                return "skip" if complete else "conflict"
        elif os.path.lexists(TMP):
            return "busy"
        status = stage_browser(db, count, component)
        if status == "limited" or not unchanged(raw):
            return "limited"
        if not retry and (status in ("missing", "changed") or new != raw):
            journal = [before, fingerprint(new, rows), hashlib.sha256(raw).hexdigest()]
            publish(PENDING, "\n".join(journal).encode())
        if status == "missing":
            return "missing"
        if new != raw:
            publish(TMP, new)
            staged = True
            if not unchanged(raw):
                return "conflict"
            exchange(TMP, PREF)
            installed = True
            sync_parent(PREF)
            if not regular(TMP) or TMP.read_bytes() != raw:
                return "conflict"
        if not unchanged(new):
            return "conflict"
        db.commit()
        installed = False
        if staged:
            TMP.unlink()
            staged = False
            sync_parent(PREF)
        PENDING.unlink(missing_ok=True)
        sync_parent(PENDING)
        return "changed" if new != raw else status
    finally:
        try:
            if db.in_transaction:
                db.rollback()
            if installed and unchanged(new):
                exchange(TMP, PREF)
                sync_parent(PREF)
        finally:
            db.close()
            if staged and regular(TMP) and TMP.read_bytes() == new:
                TMP.unlink()


if __name__ == "__main__":
    # Do not open an Android-controlled SQLite database with host root privileges.
    root = Path(sys.argv[1]).resolve(strict=True)
    home = root / "data/com.android.launcher3"
    if home.resolve(strict=True) != home or not stat.S_ISDIR(home.stat().st_mode):
        sys.exit(2)
    owner = home.stat()
    if not 10000 <= owner.st_uid < 20000 or owner.st_gid != owner.st_uid:
        sys.exit(2)
    os.umask(0o077)
    os.chroot(home)
    os.chdir("/")
    os.setgroups([])
    os.setgid(owner.st_gid)
    os.setuid(owner.st_uid)
    print(initialize(sys.argv[2], sys.argv[3] == "true"))
