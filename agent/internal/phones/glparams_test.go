package phones

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"testing"
)

// 契约：import-model.py 的 gl_params_of 产出的 JSON（键 = GL 名）能被 GLParams 正确反序列化。
func TestGLParamsJSONUnmarshal(t *testing.T) {
	raw := `{
		"MAX_TEXTURE_SIZE": 16384,
		"MAX_VIEWPORT_DIMS": [16384, 16384],
		"ALIASED_POINT_SIZE_RANGE": [1, 1023],
		"MAX_TEXTURE_LOD_BIAS": 16,
		"MAX_UNIFORM_BLOCK_SIZE": 65536,
		"precision": {"VERTEX_HIGH_FLOAT": [127, 127, 23]}
	}`
	var g GLParams
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		t.Fatalf("反序列化失败：%v", err)
	}
	if g.MaxTextureSize == nil || *g.MaxTextureSize != 16384 {
		t.Error("MAX_TEXTURE_SIZE 没解出来")
	}
	if len(g.MaxViewportDims) != 2 || g.MaxViewportDims[0] != 16384 {
		t.Error("MAX_VIEWPORT_DIMS 没解出来")
	}
	if g.MaxTextureLodBias == nil || *g.MaxTextureLodBias != 16 {
		t.Error("MAX_TEXTURE_LOD_BIAS 没解出来")
	}
	if p := g.Precision["VERTEX_HIGH_FLOAT"]; len(p) != 3 || p[0] != 127 {
		t.Error("precision 没解出来")
	}
	// 走一遍 clamp：16384 → 16383
	recs, _ := decodeNumTable(buildGLNumTable(&g))
	if recs[glMaxTextureSize].i0 != 16383 {
		t.Errorf("clamp 后应 16383，得 %d", recs[glMaxTextureSize].i0)
	}
}

// decodeNumTable 按 pp_glshim.c 解析 PPGLNUM1 body 的同一套布局解回来，用来验证编码契约。
type decRec struct {
	kind   byte
	i0, i1 int64
	f0, f1 float32
}

func decodeNumTable(body []byte) (map[uint32]decRec, map[[2]uint32][3]int32) {
	recs := map[uint32]decRec{}
	precs := map[[2]uint32][3]int32{}
	if len(body) < 1 {
		return recs, precs
	}
	n := int(body[0])
	off := 1
	for i := 0; i < n; i++ {
		r := body[off : off+24]
		pname := binary.LittleEndian.Uint32(r[0:])
		kind := r[4]
		d := decRec{kind: kind}
		if kind == kindFloat || kind == kindFvec2 {
			d.f0 = math.Float32frombits(binary.LittleEndian.Uint32(r[8:]))
			d.f1 = math.Float32frombits(binary.LittleEndian.Uint32(r[16:]))
		} else {
			d.i0 = int64(binary.LittleEndian.Uint64(r[8:]))
			d.i1 = int64(binary.LittleEndian.Uint64(r[16:]))
		}
		recs[pname] = d
		off += 24
	}
	np := int(body[off])
	off++
	for i := 0; i < np; i++ {
		r := body[off : off+20]
		st := binary.LittleEndian.Uint32(r[0:])
		pt := binary.LittleEndian.Uint32(r[4:])
		precs[[2]uint32{st, pt}] = [3]int32{
			int32(binary.LittleEndian.Uint32(r[8:])),
			int32(binary.LittleEndian.Uint32(r[12:])),
			int32(binary.LittleEndian.Uint32(r[16:])),
		}
		off += 20
	}
	return recs, precs
}

func TestAdrenoFallbackClampsToMali(t *testing.T) {
	body := buildGLNumTable(&adrenoGLParams)
	if body == nil {
		t.Fatal("Adreno 兜底表应产出记录")
	}
	recs, _ := decodeNumTable(body)

	// clamp↓：Adreno 16384 > Mali 16383 → 报 16383（绝不超硬件）
	for _, p := range []uint32{glMaxTextureSize, glMaxCubeMapTextureSize, glMaxRenderbufferSize} {
		if got := recs[p].i0; got != 16383 {
			t.Errorf("pname %#x 应 clamp 到 16383，得 %d", p, got)
		}
	}
	if r := recs[glMaxViewportDims]; r.i0 != 16383 || r.i1 != 16383 {
		t.Errorf("MAX_VIEWPORT_DIMS 应 clamp 到 16383,16383，得 %d,%d", r.i0, r.i1)
	}
	// MAX_FRAGMENT_INPUT_COMPONENTS：Adreno 128 > Mali 124 → 124
	if got := recs[glMaxFragmentInputComponents].i0; got != 124 {
		t.Errorf("MAX_FRAGMENT_INPUT_COMPONENTS 应 clamp 到 124，得 %d", got)
	}
	// MAX_ELEMENTS_*：Adreno 2^31-1 > Mali 16777216 → 16777216
	for _, p := range []uint32{glMaxElementsVertices, glMaxElementsIndices} {
		if got := recs[p].i0; got != 16777216 {
			t.Errorf("pname %#x 应 clamp 到 16777216，得 %d", p, got)
		}
	}
	// ✓Adreno（低于 Mali，原样报）：数值上限参数
	cases := map[uint32]int64{
		glMaxVertexUniformVectors:      256,
		glMaxFragmentUniformVectors:    256,
		glMaxTextureImageUnits:         16,
		glMaxCombinedTextureImageUnits: 96,
		glMax3DTextureSize:             2048,
		glMaxArrayTextureLayers:        2048,
		glMaxUniformBufferBindings:     84,
		glMaxVertexUniformBlocks:       14,
		glMaxFragmentUniformBlocks:     14,
	}
	for p, want := range cases {
		if got := recs[p].i0; got != want {
			t.Errorf("pname %#x 应报 %d，得 %d", p, want, got)
		}
	}
	// int64 参数
	if r := recs[glMaxElementIndex]; r.kind != kindInt64 || r.i0 != 2147483647 {
		t.Errorf("MAX_ELEMENT_INDEX kind/值不对：kind=%d i0=%d", r.kind, r.i0)
	}
	if r := recs[glMaxUniformBlockSize]; r.kind != kindInt64 || r.i0 != 65536 {
		t.Errorf("MAX_UNIFORM_BLOCK_SIZE kind/值不对：kind=%d i0=%d", r.kind, r.i0)
	}
	// float：LOD_BIAS Adreno 16 < Mali 255.996 → 16
	if r := recs[glMaxTextureLodBias]; r.kind != kindFloat || r.f0 != 16 {
		t.Errorf("MAX_TEXTURE_LOD_BIAS kind/值不对：kind=%d f0=%v", r.kind, r.f0)
	}
	// MIN_PROGRAM_TEXEL_OFFSET：-8（max(目标,Mali下限)）
	if got := recs[glMinProgramTexelOffset].i0; got != -8 {
		t.Errorf("MIN_PROGRAM_TEXEL_OFFSET 应 -8，得 %d", got)
	}
}

func TestGLParamsNilNoTable(t *testing.T) {
	if buildGLNumTable(nil) != nil {
		t.Error("nil 应产出 nil 表")
	}
	if buildGLNumTable(&GLParams{}) != nil {
		t.Error("空 GLParams 应产出 nil 表（无参数可写）")
	}
}

func TestFloatRangeClampAndPrecision(t *testing.T) {
	// 真机录了 ALIASED 范围 + 精度的情形（模拟 import 真高通机）
	g := &GLParams{
		AliasedPointSizeRange: []float64{1, 1023},
		AliasedLineWidthRange: []float64{1, 8},
		Precision: map[string][]int32{
			"VERTEX_HIGH_FLOAT":   {127, 127, 23},
			"FRAGMENT_HIGH_INT":   {31, 30, 0},
		},
	}
	body := buildGLNumTable(g)
	if body == nil {
		t.Fatal("应产出记录")
	}
	recs, precs := decodeNumTable(body)
	// point max 1023 < Mali 1024 → 1023；line max 8 < Mali 4095.94 → 8
	if r := recs[glAliasedPointSizeRange]; r.kind != kindFvec2 || r.f0 != 1 || r.f1 != 1023 {
		t.Errorf("ALIASED_POINT_SIZE_RANGE 不对：%v", r)
	}
	if r := recs[glAliasedLineWidthRange]; r.kind != kindFvec2 || r.f1 != 8 {
		t.Errorf("ALIASED_LINE_WIDTH_RANGE 不对：%v", r)
	}
	if p := precs[[2]uint32{0x8B31, 0x8DF2}]; p != [3]int32{127, 127, 23} {
		t.Errorf("VERTEX_HIGH_FLOAT 精度不对：%v", p)
	}
	if p := precs[[2]uint32{0x8B30, 0x8DF5}]; p != [3]int32{31, 30, 0} {
		t.Errorf("FRAGMENT_HIGH_INT 精度不对：%v", p)
	}
}

func TestFallbackByRenderer(t *testing.T) {
	cases := map[string]bool{
		"Adreno (TM) 750": true,
		"Adreno (TM) 740": true,
		"Adreno (TM) 830": true,
		"Adreno (TM) 660": true,
		"Adreno (TM) 540": false, // 5xx 不在兜底范围
		"Mali-G720-Immortalis MC12": false,
		"Xclipse 940":               false,
	}
	for r, want := range cases {
		got := fallbackGLParams(r) != nil
		if got != want {
			t.Errorf("fallbackGLParams(%q)=%v，想要 %v", r, got, want)
		}
	}
}
