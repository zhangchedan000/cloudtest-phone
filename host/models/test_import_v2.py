import io
import zipfile
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest


class ImportV2(unittest.TestCase):
    def test_rejected_power_never_published(self):
        for version in (15, 16):
            with tempfile.TemporaryDirectory() as d:
                root = pathlib.Path(d)
                script = pathlib.Path(__file__).with_name("import-model.py")
                def submit(text, *args):
                    data = io.BytesIO()
                    with zipfile.ZipFile(data, "w") as z:
                        z.writestr("desc.txt", text)
                    with zipfile.ZipFile(root / "test.zip", "w") as z:
                        z.writestr("model.json", json.dumps(dict(id="test-board", schema=1,
                            androidVersions=[version], values=dict(model="V", brand="Fixture"))))
                        z.writestr("product/media/bootanimation.zip", data.getvalue())
                    return subprocess.run([sys.executable, "-B", "-X", "utf8", str(script), "--out", d,
                                           *args, str(root / "test.zip")], capture_output=True).returncode
                self.assertEqual(submit("abc", "--dry-run"), 0)
                self.assertFalse((root / "power").exists())
                self.assertEqual(submit("abc"), 0)
                old = list((root / "power").glob("*.zip"))
                self.assertEqual(len(old), 1)
                self.assertEqual(submit("def", "--replace", "--protected=test-board"), 2)
                self.assertEqual(submit("ghi"), 2)
                self.assertEqual(list((root / "power").glob("*.zip")), old)
                self.assertEqual(submit("def", "--replace"), 0)
                self.assertEqual(len(list((root / "power").glob("*.zip"))), 2)

    def test_conflicts_never_overwrite(self):
        with tempfile.TemporaryDirectory() as d:
            root = pathlib.Path(d)
            script = pathlib.Path(__file__).with_name("import-model.py")
            def submit(*models):
                args = []
                for i, model in enumerate(models):
                    f = root / (str(i) + ".json")
                    f.write_text(json.dumps(dict(id="test-v2", schema=1, values=dict(
                        model=model, brand="Fixture", androidVersions=[15]))))
                    args.append(str(f))
                return subprocess.run([sys.executable, "-B", "-X", "utf8", str(script),
                                       "--out", d] + args, capture_output=True).returncode
            dest = root / "models/test-v2.json"
            self.assertEqual(submit("a", "b"), 2)
            self.assertEqual(submit("b", "a"), 2)
            self.assertFalse(dest.exists())
            self.assertEqual(submit("a", "a"), 0)
            saved = dest.read_bytes()
            self.assertEqual(json.loads(saved)['q1Validation']['targets'], [15, 16])
            self.assertEqual(submit("b"), 2)
            self.assertEqual(saved, dest.read_bytes())
            self.assertEqual(submit("a"), 0)

    def test_explicit_replace_and_new_ids(self):
        with tempfile.TemporaryDirectory() as d:
            root = pathlib.Path(d)
            source = root / "sample.json"
            script = pathlib.Path(__file__).with_name("import-model.py")
            dest = root / "models" / "v2-model.json"

            def run(version, *flags):
                source.write_text(json.dumps(dict(id="v2-model", schema=1,
                                                 values=dict(model="V", brand="Fixture"),
                                                 androidVersions=[version])))
                result = subprocess.run([sys.executable, "-B", "-X", "utf8", str(script),
                                         "--out", d, *flags, str(source)], capture_output=True)
                return result.returncode

            self.assertEqual(run(15, "--dry-run"), 0)
            self.assertFalse(dest.exists())
            self.assertEqual(run(15), 0)
            first = dest.read_bytes()
            self.assertEqual(run(16, "--replace", "--protected=v2-model"), 2)
            self.assertEqual(dest.read_bytes(), first)
            self.assertEqual(run(16, "--replace"), 0)
            self.assertEqual(json.loads(dest.read_bytes())["q1Validation"]["targets"], [16])
            copies = list((root / "revisions").glob("*.json"))
            self.assertEqual(len(copies), 1)
            self.assertEqual(json.loads(copies[0].read_bytes()), json.loads(first))
