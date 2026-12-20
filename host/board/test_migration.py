import hashlib
import io
import json
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).parent))
import store_bundle as bundle


class Migration(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.folder = Path(tmp.name)
        self.images = {}
        manifest = []
        with tarfile.open(self.folder / bundle.ARCHIVE, 'w:gz') as tar:
            def add(name, obj):
                b = json.dumps(obj).encode()
                info = tarfile.TarInfo(name)
                info.size = len(b)
                tar.addfile(info, io.BytesIO(b))
                return 'sha256:' + hashlib.sha256(b).hexdigest()
            for i, tag in enumerate(bundle.TAGS):
                name = str(i) + '.json'
                self.images[tag] = {'id': add(name, {'rootfs': {}, 'version': i})}
                manifest.append(dict(RepoTags=[tag], Config=name))
            add('manifest.json', manifest)
        (self.folder / bundle.LIST).write_text('\n'.join(bundle.TAGS))
        (self.folder / bundle.INDEX).write_text(json.dumps(dict(format=2, images=self.images)))
        self.seal()

    def seal(self):
        (self.folder / 'MANIFEST.txt').write_text(''.join(
            bundle.sha(self.folder / name) + '  ' + name + '\n' for name in bundle.FILES[:3]))

    def test_both_versions(self):
        self.assertEqual(bundle.check(self.folder), self.images)
        rows = [tag+' '+info['id'] for tag, info in self.images.items()]
        with patch.object(bundle.sp,'check_output',return_value='\n'.join(rows)):
            self.assertFalse(bundle.plan(self.images))
        for row in rows:
            with patch.object(bundle.sp,'check_output',return_value=row+'bad'):
                with self.assertRaises(ValueError):
                    bundle.plan(self.images)

    def test_empty_list_and_wrong_id(self):
        (self.folder / bundle.LIST).write_text('')
        self.seal()
        with self.assertRaises(ValueError):
            bundle.check(self.folder)
        with self.assertRaises(ValueError):
            bundle.check_ids({}, self.images)

    def test_load_failure(self):
        with patch.object(bundle, 'plan', return_value=True), patch.object(
                bundle.sp,'run',side_effect=bundle.sp.CalledProcessError(1, 'load')):
            with self.assertRaises(bundle.sp.CalledProcessError):
                bundle.transfer(self.folder, True)
        (self.folder / bundle.ARCHIVE).write_bytes(b'bad')
        with self.assertRaises(ValueError):
            bundle.check(self.folder)

class ComponentCheck(unittest.TestCase):
    def test_codec_content(self):
        import q1_inventory as inv
        self.assertEqual(inv.verify_codec(dict(inv.CODEC)), "matched-261")
        for name in inv.CODEC:
            broken = dict(inv.CODEC)
            del broken[name]
            self.assertEqual(inv.verify_codec(broken), "review-required")
            broken[name] = "unrecognized"
            self.assertEqual(inv.verify_codec(broken), "review-required")


class LabelGateTests(unittest.TestCase):
    def test_v2_label_sample(self):
        import os
        script = (Path(__file__).resolve().parents[1] / "image/add-selinux.sh").read_text(encoding="utf-8")
        probe = script.split("has_labels() {", 1)[1].split("<<'PY'\n", 1)[1].split("\nPY\n", 1)[0]
        labels = ["init_exec", "zygote_exec", "servicemanager_exec", "mediacodec_exec", "vendor_configs_file"]
        valid = [("u:object_r:" + key + ":s0").encode() for key in labels]
        for fail in (None, 0, 3, 4):
            values = valid.copy()
            if fail is not None:
                values[fail] = b"u:object_r:unlabeled:s0"
            with patch("sys.argv", ["-", "/layer", "1"]), patch.object(os.path, "lexists", return_value=True), patch.object(os, "getxattr", side_effect=values, create=True):
                if fail is None:
                    exec(probe, {})
                else:
                    with self.assertRaises(SystemExit):
                        exec(probe, {})
