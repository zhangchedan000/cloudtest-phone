import json
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import unittest
import zipfile

convert = runpy.run_path(str(Path(__file__).with_name("import-model.py")))["convert"]


class PowerImport(unittest.TestCase):
    def test_model_json(self):
        custom = {"boot": {"style": "wave", "color": "#123ABC"}}
        with TemporaryDirectory() as d:
            path = Path(d, "model.json")
            for source in [{"values": {"powerAnimation": custom}}, {"values": {}, "powerAnimation": custom}]:
                source.update(brand="New", model="N1", marketName="New One")
                path.write_text(json.dumps(source))
                model, _ = convert(str(path), {}, "test", 8)
                self.assertEqual(model["values"]["powerAnimation"], custom)
                self.assertEqual(model["values"]["marketName"], "New One")

    def test_device_package(self):
        with TemporaryDirectory() as d:
            path = Path(d, "model.zip")
            for custom in [None, {"shutdown": {"style": "bloom"}}]:
                with zipfile.ZipFile(path, "w") as package:
                    package.writestr("meta.json", "{}")
                    package.writestr("device_info.json", json.dumps({"powerAnimation": custom}))
                    package.writestr("props.txt", "ro.product.brand=New\nro.product.model=N2\nro.build.version.release=15\n")
                model, _ = convert(str(path), {}, "test", 8, loose=True)
                self.assertEqual(model["values"]["model"], "N2")
                self.assertEqual(model["values"].get("powerAnimation"), custom)

    def test_collect_standard_files(self):
        from unittest.mock import patch
        collect = runpy.run_path(str(Path(__file__).with_name("collect-model.py")))["collect_power"]
        saved = {}

        def adb(serial, mode, cmd, binary):
            self.assertEqual((serial, mode, binary), ("unit", "exec-out", True))
            if "/product/media/bootanimation.zip " in cmd:
                return b"PK\x03\x04boot"
            if "/system/media/shutdownanimation.zip " in cmd:
                return b"PK\x03\x04shutdown"
            return b"permission denied"

        with patch.dict(collect.__globals__, adb=adb):
            collect("unit", saved.__setitem__)
        self.assertEqual(saved, {"media/bootanimation.zip": b"PK\x03\x04boot",
                                 "media/shutdownanimation.zip": b"PK\x03\x04shutdown"})

    def test_nested_package(self):
        import io
        mod = runpy.run_path(str(Path(__file__).with_name("import-model.py")))
        inner = io.BytesIO()
        with zipfile.ZipFile(inner, "w") as z:
            z.writestr("phone/props.txt", "model")
            z.writestr("phone/product/media/bootanimation.zip", b"boot")
        with TemporaryDirectory() as d:
            path = Path(d, "nested.zip")
            with zipfile.ZipFile(path, "w") as z:
                z.writestr("media/shutdownanimation.zip", b"shutdown")
                z.writestr("phone.zip", inner.getvalue())
            pkg = mod["Pkg"](str(path))
            self.assertEqual(pkg.files["props.txt"], b"model")
            self.assertEqual(pkg.files["media/shutdownanimation.zip"], b"shutdown")
            self.assertEqual(pkg.files["product/media/bootanimation.zip"], b"boot")
