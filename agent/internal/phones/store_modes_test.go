package phones

import (
	"encoding/json"
	"testing"
	"testing/fstest"
)

func TestStoreModesOnImport(t *testing.T) {
	s := &Service{cfg: Config{GPUMode: "host", GPUFamily: "Mali-G610"}}
	for _, suffix := range []string{"", ",\"androidVersions\":null", ",\"androidVersions\":[]"} {
		raw := []byte(`{"id":"future","gpuFamily":"Other","tier":"disguised","extra":42` + suffix + "}")
		fs := fstest.MapFS{"models/future.json": {Data: raw}}
		for i := 0; i < 2; i++ {
			models, err := readModels(fs, "models", false)
			if err != nil || len(models) != 1 {
				t.Fatal(err, models)
			}
			m := models[0]
			var profile map[string]json.RawMessage
			if json.Unmarshal(m.Raw, &profile) != nil || string(profile["androidVersions"]) != "[]" || string(profile["extra"]) != "42" ||
				m.AndroidVersions == nil || m.Validation == nil || len(m.Validation.Targets) != 2 || string(fs["models/future.json"].Data) != string(raw) {
				t.Fatal("lost version or extension data", string(m.Raw))
			}
			if modes := s.StoreGPUModes(m); len(modes) != 1 || modes[0] != "board" {
				t.Fatal(modes)
			}
			m.GPUFamily = s.cfg.GPUFamily
			if len(s.StoreGPUModes(m)) != 2 {
				t.Fatal("matching family must retain default")
			}
		}
	}
}
