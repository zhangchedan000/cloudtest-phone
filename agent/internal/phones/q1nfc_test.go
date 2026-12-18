package phones

import (
	"reflect"
	"strings"
	"testing"
)

func TestQ1GMSNFCPlan(t *testing.T) {
	for _, tt := range []struct {
		name         string
		v            int
		gms, virtual bool
		features     []string
		want         bool
	}{
		{"full", 16, true, true, []string{q1NFC, q1AnyNFC, q1HCE, q1NFC + ".hcef", q1NFC + ".ese", q1NFC + ".uicc"}, true},
		{"minimal", 16, true, true, []string{q1NFC}, true},
		{"versioned", 16, true, true, []string{" " + q1NFC + "=1", q1NFC}, true},
		{"missing", 16, true, true, nil, false},
		{"without", 16, true, true, []string{"android.hardware.camera"}, false},
		{"orphan", 16, true, true, []string{q1AnyNFC, q1HCE}, false},
		{"15", 15, true, true, []string{q1NFC}, true}, {"15 orphan", 15, true, true, []string{q1HCE}, false},
		{"other", 17, true, true, []string{q1NFC}, false},
		{"no store", 16, false, true, []string{q1NFC}, false},
		{"no controller", 16, true, false, []string{q1NFC}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, img := range []map[string]int{{}, {q1NFC: 0, q1HCE: 0, q1AnyNFC: 0}} {
				orig := append([]string(nil), tt.features...)
				add, remove := planFeatures(img, parseFeatureList(tt.features), nil, 0)
				storeOnlyFeatures(add)
				prev := append([]string{}, remove...)
				prior := map[string]int{}
				for k, v := range add {
					prior[k] = v
				}
				remove = planStoreNFC(tt.v, tt.gms, tt.virtual, tt.features, img, add, remove)
				if !reflect.DeepEqual(orig, tt.features) {
					t.Fatal("mutated model")
				}
				if (tt.v != 15 && tt.v != 16) || !tt.gms || !tt.virtual || len(tt.features) == 0 {
					if !reflect.DeepEqual(prior, add) || !reflect.DeepEqual(prev, append([]string{}, remove...)) {
						t.Fatal("outside scope", add, remove)
					}
					continue
				}
				for _, k := range []string{q1NFC, q1HCE, q1AnyNFC} {
					_, exists := img[k]
					_, added := add[k]
					want := tt.want && (tt.v == 16 || k != q1HCE)
					if (exists && !contains(remove, k) || added) != want || added && contains(remove, k) {
						t.Fatal(k, add, remove)
					}
				}
				for _, k := range []string{"nfc.hcef", "nfc.ese", "nfc.uicc", "camera.concurrent"} {
					if _, ok := add["android.hardware."+k]; ok {
						t.Fatal(k)
					}
				}
				if tt.want && tt.v == 16 && len(img) == 0 {
					b, e := featuresXML([]byte("<permissions></permissions>"), add, remove)
					if e != nil || strings.Count(string(b), q1HCE) != 1 {
						t.Fatal(string(b), e)
					}
				}
			}
		})
	}
}
func TestQ1GMSNFCAudit(t *testing.T) {
	for _, v := range []int{15, 16} {
		for _, declared := range []bool{false, true} {
			h := HardwareCheck{State: "ok", Capabilities: map[string]DeviceCapability{"nfc": {Requested: "listed", Declared: true, Status: "virtual_service"}, "nfc.any": {Requested: "listed", Declared: true}, "nfc.hce": {Requested: "unlisted", Declared: declared}}}
			h.auditStoreNFC(v)
			if (h.State == "warning") != (v == 16 && !declared) {
				t.Fatal(h)
			}
			if (len(h.Defaults) == 1) != (v == 16 && declared) {
				t.Fatal(h)
			}
		}
	}
}
