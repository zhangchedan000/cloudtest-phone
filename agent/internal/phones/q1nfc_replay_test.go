package phones

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQ1StoreNFCReplay(t *testing.T) {
	file := os.Getenv("Q1_NFC_FIXTURE")
	if file == "" {
		t.Skip("optional profile replay")
	}
	var profiles []struct {
		Version  int
		ID       string
		Features []string
		Image    string
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &profiles); err != nil {
		t.Fatal(err)
	}
	if len(profiles) == 0 {
		t.Fatal("empty inventory")
	}
	for _, m := range profiles {
		img := map[string]int{}
		xmlFiles, _ := filepath.Glob(filepath.Join(m.Image, "*.xml"))
		if len(xmlFiles) == 0 {
			t.Fatal("missing permission files")
		}
		for _, f := range xmlFiles {
			b, e := os.ReadFile(f)
			if e != nil {
				t.Fatal(e)
			}
			parseFeatureXML(b, img)
		}
		raw := parseFeatureList(m.Features)
		add, rm := planFeatures(img, raw, nil, maxDeqpLevel(m.Version))
		storeOnlyFeatures(add)
		rm = planStoreNFC(m.Version, true, true, m.Features, img, add, rm)
		b, e := featuresXML([]byte("<permissions></permissions>"), add, rm)
		if e != nil {
			t.Fatal(e)
		}
		parseFeatureXML(b, img)
		for _, k := range rm {
			delete(img, k)
		}
		_, nfc := img[q1NFC]
		_, hce := img[q1HCE]
		_, requested := raw[q1NFC]
		if nfc != requested || hce != (requested && m.Version == 16) || strings.Contains(string(b), "android.hardware.nfc.hcef") {
			t.Fatal(m.ID, nfc, hce, requested)
		}
		t.Logf("PASS_PROFILE %d %s nfc=%t hce=%t", m.Version, m.ID, nfc, hce)
	}
}
