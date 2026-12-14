import json
from pathlib import Path
import runpy
import unittest

parse = runpy.run_path(str(Path(__file__).with_name("import-model.py")))["cameras_of"]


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


if __name__ == "__main__":
    unittest.main()
