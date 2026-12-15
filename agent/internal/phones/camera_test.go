package phones

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

const emuBack = `{
 "android.lens.facing": ["BACK"],
 "android.sensor.info.pixelArraySize": ["1856", "1392"],
 "android.sensor.info.activeArraySize": ["0", "0", "1856", "1392"],
 "android.sensor.orientation": ["90"],
 "android.flash.info.available": ["TRUE"],
 "android.scaler.availableStreamConfigurations": ["35", "1856", "1392", "INPUT", "33", "1856", "1392", "OUTPUT", "33", "1280", "720", "OUTPUT", "32", "1856", "1392", "OUTPUT",],
 "android.scaler.availableMinFrameDurations": ["33", "1856", "1392", "33331760", "33", "1280", "720", "33331760",],
 "android.scaler.availableStallDurations": ["33", "1856", "1392", "33331760",],
}`

func TestCameraConfig(t *testing.T) {
	base, err := parseCameraJSON([]byte(emuBack))
	if err != nil {
		t.Fatal(err)
	}
	front := cameraConfig(base, CameraInfo{Facing: "front", Width: 1600, Height: 1200, FocalLengths: []float64{3.64}, Apertures: []float64{2.45}, Orientation: 270})
	if front["android.lens.facing"][0] != "FRONT" || front["android.flash.info.available"][0] != "FALSE" || front["android.sensor.orientation"][0] != "270" {
		t.Fatalf("前摄朝向 / 闪光灯 / 方向不对：%v", front)
	}
	if strings.Join(front["android.sensor.info.pixelArraySize"], "x") != "1600x1200" || front["android.lens.info.availableFocalLengths"][0] != "3.64" {
		t.Fatalf("尺寸 / 焦距不对")
	}
	sc := strings.Join(front["android.scaler.availableStreamConfigurations"], ",")
	if sc != "33,1280,720,OUTPUT,32,1600,1200,OUTPUT,33,1600,1200,OUTPUT,35,1600,1200,OUTPUT,34,1600,1200,OUTPUT" {
		t.Fatalf("尺寸列表不对：%s", sc)
	}
	back := cameraConfig(base, CameraInfo{Facing: "back", Width: 4096, Height: 3072})
	if st := strings.Join(back["android.scaler.availableStallDurations"], ","); st != "33,1856,1392,33331760,33,4096,3072,81788928" {
		t.Fatalf("拍照停顿时间要按像素算：%v", st)
	}
	if base["android.sensor.info.pixelArraySize"][0] != "1856" {
		t.Fatal("不能改到底本")
	}
}

func TestPickCameraDefaults(t *testing.T) {
	m := &Model{Cameras: []CameraInfo{{Facing: "back", Width: 800}, {Facing: "back", Width: 4000, Height: 3000}}}
	if c := pickCamera(m, "back"); c.Orientation != 90 || c.Width != 4000 {
		t.Fatalf("后摄：%+v", c)
	}
	if c := pickCamera(m, "front"); c.Width != 3264 {
		t.Fatalf("没录前摄用一般值：%+v", c)
	}
}

func TestImportedCameraAndAudioModel(t *testing.T) {
	svc := newImportService(t)
	input := `{"id":"sample","values":{
		"model":"Example","audio":{"earpiece":false,"wiredHeadset":true},
		"cameras":[
			{"cameraId":null,"facing":0,"width":"1920","height":"1080","orientation":"0"},
			{"cameraId":null,"facing":0,"supportedSizes":"1280x720","focalLengths":["2.5"]},
			{"cameraId":2,"facing":"BACK","width":4000,"height":3000,"orientation":180}
		]},"audio":{"driverName":"Lab","wiredHeadset":false}}`
	res, err := svc.ImportModels(context.Background(), map[string][]byte{"sample.json": []byte(input)})
	if err != nil || res.Local != 1 {
		t.Fatalf("import: %v %v", err, res)
	}
	m := svc.model("sample")
	if m == nil || m.Audio.DriverName != "Lab" || m.Audio.Wired == nil || *m.Audio.Wired ||
		m.Audio.Earpiece == nil || *m.Audio.Earpiece {
		t.Fatal("missing audio override or inherited earpiece setting")
	}
	data, err := json.Marshal(m.Cameras)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded Model
	if err := json.Unmarshal(data, &reloaded.Cameras); err != nil {
		t.Fatal(err)
	}
	base, err := parseCameraJSON([]byte(emuBack))
	if err != nil {
		t.Fatal(err)
	}
	list := cameraList(base, &reloaded)
	if len(list) != 3 || list[0]["android.sensor.orientation"][0] != "0" ||
		list[1]["android.sensor.orientation"][0] != "270" || list[2]["android.sensor.orientation"][0] != "180" ||
		list[1]["android.lens.info.availableFocalLengths"][0] != "2.5" {
		t.Fatalf("unexpected cameras after round trip: %s", data)
	}
}

func TestCameraList(t *testing.T) {
	base, err := parseCameraJSON([]byte(emuBack))
	if err != nil {
		t.Fatal(err)
	}
	var m Model
	if err := json.Unmarshal([]byte(`{"cameras":[
 {"cameraId":"0","facing":"back","width":4096,"height":3072,"focalLengths":[5.59]},
 {"cameraId":1,"facing":"front","width":2304,"height":1728,"orientation":0},
 {"cameraId":"2","facing":"back","width":4096,"height":3072,"focalLengths":[5.59]},
 {"cameraId":"3","facing":"back","width":3200,"height":2400,"focalLengths":[1.68]},
 {"cameraId":"4","facing":"front","width":3008,"height":2080}
 ]}`), &m); err != nil {
		t.Fatal(err)
	}
	cams := cameraList(base, &m)
	if len(cams) != 5 || m.Cameras[1].CameraID != "1" {
		t.Fatalf("%+v", m.Cameras)
	}
	for i, want := range []string{"BACK", "FRONT", "BACK", "BACK", "FRONT"} {
		if cams[i]["android.lens.facing"][0] != want {
			t.Fatal(i, want)
		}
	}
	if cams[1]["android.sensor.orientation"][0] != "0" || cams[4]["android.sensor.orientation"][0] != "270" {
		t.Fatal("orientation")
	}
	if cams[3]["android.lens.info.availableFocalLengths"][0] != "1.68" {
		t.Fatal("lens")
	}
	cams[2]["android.sensor.info.pixelArraySize"][0] = "1000"
	if cams[0]["android.sensor.info.pixelArraySize"][0] != "4096" {
		t.Fatal("shared metadata")
	}
	if compatibleCameraHWL([]byte("unknown")) {
		t.Fatal("unsupported ABI")
	}
}
