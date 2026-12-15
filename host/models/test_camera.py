import json
from pathlib import Path
import runpy
import unittest

importer = runpy.run_path(str(Path(__file__).with_name("import-model.py")))
parse = importer["cameras_of"]


class Package:
    def __init__(self, camera, extra=None):
        self.files = {"camera.json": camera,
                      "device_info.json": {"camera": {"cameras": extra or []}}}

    def text(self, name):
        return json.dumps(self.files.get(name))


class CameraImport(unittest.TestCase):
    def test_both_files(self):
        main = {"facing": 1, "streamConfigurationMap": [[1920, 1080], [4096, 3072]],
                "focalLengths": [5.59], "apertures": ["1.80"]}
        front = {"facing": 0, "streamConfigurationMap": [[2304, 1728]]}
        extra = [{"cameraId": str(i), "facing": f, "supportedSizes": ["3200x2400"]}
                 for i, f in enumerate(["back", "front", "back", "back"])]
        cams = parse(Package({"camera": [main, front, main]}, extra))
        self.assertEqual([x["cameraId"] for x in cams], ["0", "1", "2", "3"])
        self.assertEqual([x["width"] for x in cams], [4096, 2304, 4096, 3200])
        self.assertEqual(cams[2]["apertures"], [1.8])

    def test_children(self):
        ch = {"android.sensor.info.pixelArraySize": ["4000", "3000"],
              "android.lens.facing": ["BACK"], "android.sensor.orientation": ["0"]}
        cams = parse(Package([{"id": 0, "characteristics": ch},
                              {"id": 2, "parent_id": 0, "characteristics": ch}]))
        self.assertEqual(cams[1]["parentId"], "0")
        self.assertEqual(cams[0]["orientation"], 0)

    def test_device_info_only(self):
        cams = parse(Package(None, [{"cameraId": i, "facing": "back", "supportedSizes": ["1280x720"]}
                                    for i in range(3)]))
        self.assertEqual(len(cams), 3)

    def test_mixed_ids_and_sizes(self):
        main = {"facing": 1, "cameraId": None, "supportedSizes": "1920x1080"}
        cams = parse(Package({"camera": {"cameras": [
            main, dict(main, cameraId="  ", supportedSizes=[1280, 720]),
            dict(main, cameraId=0, supportedSizes=["800x600", "640x480"])]}}))
        self.assertEqual([x["cameraId"] for x in cams], ["3", "1", "0"])
        self.assertEqual([x["width"] for x in cams], [1920, 1280, 800])

    def test_bad_optional_data_does_not_break_import(self):
        pkg = Package([{"cameraId": 0, "characteristics": "bad", "facing": "Back",
                        "streamConfigurationMap": 123, "supportedSizes": ["960x720"]}])
        pkg.files["device_info.json"]["camera"] = [
            {"cameraId": 1, "facing": " FRONT ", "width": 800, "height": 600}]
        self.assertEqual([x["facing"] for x in parse(pkg)], ["back", "front"])

    def test_invalid_camera_model_is_reported(self):
        with self.assertRaisesRegex(ValueError, "摄像头"):
            importer["normalize_model_json"]({"values": {}, "cameras": [{"facing": 0}]}, "test", "sample")

    def test_audio_label_inputs(self):
        model = {"model": "Phone", "socModel": "Top", "values": {"socModel": "Chip"}}
        result = importer["normalize_model_json"](model, "test", "sample")
        self.assertEqual(result["values"], {"model": "Phone", "socModel": "Chip"})


if __name__ == "__main__":
    unittest.main()
