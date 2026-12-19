import hashlib
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import play15 as play


class PlayImageTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.files = {}
        for app in play.APPS:
            name = Path(app) / f"{app}.apk"
            data = app.encode()
            (self.root / app).mkdir()
            (self.root / name).write_bytes(data)
            self.files[name] = hashlib.sha256(data).hexdigest()

    def test_manifest(self):
        files = play.manifest()
        self.assertEqual([sum(f.suffix == ".apk" and f.parts[0] == app for f in files)
                          for app in play.APPS], [12, 7])
        self.assertIn(Path("GmsCore/split_maps_core_dynamite_ondemand.apk"), files)
        for suffix in (".odex", ".vdex"):
            artifacts = [f for f in files if f.suffix == suffix]
            self.assertEqual(len(artifacts), 10)
            for f in artifacts:
                self.assertIn(f.parents[2] / (f.stem + ".apk"), files)

    def test_copy_and_verify(self):
        out = self.root / "out"
        play.copy_files(self.root, out, self.files)
        play.verify_files(out, self.files)

    def test_incomplete_or_modified_inputs_never_reach_docker(self):
        apk = self.root / "GmsCore/GmsCore.apk"
        with patch.object(play, "docker") as docker:
            apk.write_bytes(b"corrupt")
            with self.assertRaisesRegex(RuntimeError, "digest"):
                play.build(self.root, self.files)
            apk.unlink()
            with self.assertRaisesRegex(RuntimeError, "missing"):
                play.build(self.root, self.files)
            docker.assert_not_called()

    def test_extra_split(self):
        (self.root / "GmsCore/extra.apk").write_bytes(b"unexpected")
        with self.assertRaisesRegex(RuntimeError, "unexpected file"):
            play.verify_files(self.root, self.files)

    def test_modified_parent(self):
        src = {"Id": play.BASE, "RootFS": {"Layers": ["one"]}}
        wrong = {"RootFS": {"Layers": ["other", "new"]}}
        with self.assertRaisesRegex(RuntimeError, "wrong base"):
            play.check_parent(src, wrong)

    def test_unrelated_paths(self):
        for p in ["data/app", "system/build.prop", "system/product/priv-app/GmsCore/other"]:
            with self.assertRaisesRegex(RuntimeError, "outside scope"):
                play.check_scope(Path(p), self.files)


if __name__ == "__main__":
    unittest.main()
