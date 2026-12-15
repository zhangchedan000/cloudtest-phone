package phones

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AudioProfile describes the primary virtual HAL. nil means a default capability,
// false explicitly disables it. Connecting peripherals remains Android's job.
type AudioProfile struct {
	DriverName string     `json:"driverName,omitempty"`
	Author     string     `json:"author,omitempty"`
	Earpiece   *bool      `json:"earpiece,omitempty"`
	Wired      *bool      `json:"wiredHeadset,omitempty"`
	SCO        *bool      `json:"bluetoothSco,omitempty"`
	Mics       []AudioMic `json:"microphones,omitempty"`
}
type AudioMic struct {
	Description string   `json:"description"`
	Address     string   `json:"address,omitempty"`
	Location    int      `json:"location"`
	Direction   int      `json:"directionality"`
	MinSPL      *float64 `json:"minSpl,omitempty"`
	MaxSPL      *float64 `json:"maxSpl,omitempty"`
	Sensitivity *float64 `json:"sensitivity,omitempty"`
}

func audioText(s string, size int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }), " ")
	if len(s) > size {
		s = s[:size]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

func audioLevel(v *float64) string {
	if v != nil && *v >= -500 && *v <= 500 {
		return fmt.Sprintf("%g", *v)
	}
	return "?"
}

// The file has two UTF-8 header lines followed by one record per built-in mic.
// Use only framework-generated port IDs. A captured ID is local to its old boot.
func (a AudioProfile) config(values map[string]any) (string, bool) {
	name := audioText(a.DriverName, 191)
	author := audioText(a.Author, 127)
	if name == "" {
		var labels []string
		for _, keys := range [][]string{{"marketName", "model", "device"}, {"socModel", "boardPlatform"}} {
			for _, k := range keys {
				if s, _ := values[k].(string); audioText(s, 80) != "" {
					labels = append(labels, audioText(s, 80))
					break
				}
			}
		}
		name = strings.Join(labels, " / ")
		if name == "" {
			name = "Primary Audio"
		}
	}
	if author == "" {
		author = "Prism Phone / AOSP"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n", name, author)
	back := false
	n := 0
	for _, m := range a.Mics {
		desc := audioText(m.Description, 31)
		if desc == "" {
			continue
		}
		if m.Location < 0 || m.Location > 3 {
			m.Location = 0
		}
		if m.Direction < 0 || m.Direction > 5 {
			m.Direction = 0
		}
		rear := m.Address == "back" || (m.Address == "" && n == 1 && !back)
		back = back || rear
		flag := 0
		if rear {
			flag = 1
		}
		fmt.Fprintf(&b, "%d %d %d %s %s %s %s\n", flag, m.Location, m.Direction, audioLevel(m.MinSPL), audioLevel(m.MaxSPL), audioLevel(m.Sensitivity), desc)
		n++
		if n == 32 {
			break
		}
	}
	if n == 0 {
		b.WriteString("0 1 0 ? ? ? Built-In Mic\n")
	}
	return b.String(), back
}

// Only fixed port names enter the XML. All logical routes share the PCM transport.
func (a AudioProfile) policy(back bool) string {
	var attached, ports, routes strings.Builder
	var inputs []string
	port := func(name, kind string, fixed bool) {
		role := "sink"
		if strings.HasPrefix(kind, "IN_") {
			role = "source"
			inputs = append(inputs, name)
		} else {
			fmt.Fprintf(&routes, "    <route type=\"mix\" sink=\"%s\" sources=\"primary output\"/>\n", name)
		}
		fmt.Fprintf(&ports, "    <devicePort tagName=\"%s\" type=\"AUDIO_DEVICE_%s\" role=\"%s\"/>\n", name, kind, role)
		if fixed {
			fmt.Fprintf(&attached, "    <item>%s</item>\n", name)
		}
	}
	port("Speaker", "OUT_SPEAKER", true)
	port("Built-In Mic", "IN_BUILTIN_MIC", true)
	if a.Earpiece == nil || *a.Earpiece {
		port("Earpiece", "OUT_EARPIECE", true)
	}
	if back {
		port("Back Mic", "IN_BACK_MIC", true)
	}
	if a.Wired == nil || *a.Wired {
		port("Wired Headset", "OUT_WIRED_HEADSET", false)
		port("Wired Headphones", "OUT_WIRED_HEADPHONE", false)
		port("Wired Headset Mic", "IN_WIRED_HEADSET", false)
	}
	if a.SCO == nil || *a.SCO {
		port("BT SCO", "OUT_BLUETOOTH_SCO", false)
		port("BT SCO Headset", "OUT_BLUETOOTH_SCO_HEADSET", false)
		port("BT SCO Car Kit", "OUT_BLUETOOTH_SCO_CARKIT", false)
		port("BT SCO Headset Mic", "IN_BLUETOOTH_SCO_HEADSET", false)
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<module name="primary" halVersion="2.0">
  <attachedDevices>
%s  </attachedDevices>
  <defaultOutputDevice>Speaker</defaultOutputDevice>
  <mixPorts>
    <mixPort name="primary output" role="source" flags="AUDIO_OUTPUT_FLAG_PRIMARY">
      <profile name="" format="AUDIO_FORMAT_PCM_16_BIT" samplingRates="48000" channelMasks="AUDIO_CHANNEL_OUT_STEREO"/>
    </mixPort>
    <mixPort name="primary input" role="sink">
      <profile name="" format="AUDIO_FORMAT_PCM_16_BIT" samplingRates="8000,11025,16000,22050,32000,44100,48000" channelMasks="AUDIO_CHANNEL_IN_MONO,AUDIO_CHANNEL_IN_STEREO"/>
    </mixPort>
  </mixPorts>
  <devicePorts>
%s  </devicePorts>
  <routes>
%s    <route type="mix" sink="primary input" sources="%s"/>
  </routes>
</module>
`, attached.String(), ports.String(), routes.String(), strings.Join(inputs, ","))
}

func (s *Service) audioBinds(id string, m *Model, values map[string]any) ([]string, error) {
	var a AudioProfile
	if m != nil {
		a = m.Audio
	}
	if s.cfg.Tools == nil {
		return nil, fmt.Errorf("管家缺少音频模块")
	}
	conf, back := a.config(values)
	dir := filepath.Join(s.phoneDir(id), "audio")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	var binds []string
	write := func(name, dst string, data []byte) error {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0644); err != nil {
			return err
		}
		binds = append(binds, path+":/vendor/"+dst+":ro")
		return nil
	}
	for _, abi := range []string{"lib", "lib64"} {
		name := "audio-" + abi + ".so"
		data, err := fs.ReadFile(s.cfg.Tools, name)
		if err != nil {
			return nil, err
		}
		if err = write(name, abi+"/hw/audio.primary.default.so", data); err != nil {
			return nil, err
		}
	}
	if err := write("profile.conf", "etc/prism_audio.conf", []byte(conf)); err != nil {
		return nil, err
	}
	if err := write("primary_audio_policy_configuration.xml", "etc/primary_audio_policy_configuration.xml", []byte(a.policy(back))); err != nil {
		return nil, err
	}
	return binds, nil
}
