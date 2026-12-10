package phones

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
)

// GL 数值参数伪装（2026-12-10，踩坑 #247/#248）。
//
// 光改显卡名串不够：App 还会问 glGetIntegerv/Floatv/Integer64v/ShaderPrecisionFormat 那些数值上限
// （MAX_TEXTURE_SIZE、各种 MAX_*_UNIFORM_*、ALIASED_*_RANGE、着色器精度…）。这些由板子真 Mali 驱动回答，
// 一台号称 Adreno 的机器报着 Mali 的数值就是破绽（WebGL/browserleaks 一眼看穿；且同板多台数值全同 → 被归堆）。
// 这里把真机（或按显卡族兜底）的数值按 pp_glshim.c 的 "PPGLNUM1" 格式写进转接库，shim 照表回报。
//
// ★铁律（踩坑 #247 教训的延伸）：回报值 = min(目标GPU 真值, 板子 Mali 真值)，绝不报高过硬件能力的值。
//   报高了（MAX_TEXTURE_SIZE 比 Mali 大、或报 Mali 没有的能力）→ App 真去申请那么大资源 → 失败/黑屏。
//   所以每个参数都 clamp 到下面的 Mali 上限；没把握真值的参数（如某些真机没录的）干脆不写 → shim 透传真驱动。

// GLParams 真机显卡的 WebGL 可见数值上限（导入真机时由 pp-glinfo 录，或按显卡族兜底）。
// 指针 / 切片为空 = 没这个值 = 不写进 cfg = shim 透传真驱动（不凭空编一个错的目标值，编错照样是破绽）。
type GLParams struct {
	// WebGL1 / GLES2
	MaxTextureSize               *int64    `json:"MAX_TEXTURE_SIZE,omitempty"`
	MaxCubeMapTextureSize        *int64    `json:"MAX_CUBE_MAP_TEXTURE_SIZE,omitempty"`
	MaxRenderbufferSize          *int64    `json:"MAX_RENDERBUFFER_SIZE,omitempty"`
	MaxViewportDims              []int64   `json:"MAX_VIEWPORT_DIMS,omitempty"` // [w,h]
	MaxVertexAttribs             *int64    `json:"MAX_VERTEX_ATTRIBS,omitempty"`
	MaxVertexUniformVectors      *int64    `json:"MAX_VERTEX_UNIFORM_VECTORS,omitempty"`
	MaxFragmentUniformVectors    *int64    `json:"MAX_FRAGMENT_UNIFORM_VECTORS,omitempty"`
	MaxVaryingVectors            *int64    `json:"MAX_VARYING_VECTORS,omitempty"`
	MaxTextureImageUnits         *int64    `json:"MAX_TEXTURE_IMAGE_UNITS,omitempty"`
	MaxVertexTextureImageUnits   *int64    `json:"MAX_VERTEX_TEXTURE_IMAGE_UNITS,omitempty"`
	MaxCombinedTextureImageUnits *int64    `json:"MAX_COMBINED_TEXTURE_IMAGE_UNITS,omitempty"`
	MaxTextureMaxAnisotropy      *float64  `json:"MAX_TEXTURE_MAX_ANISOTROPY_EXT,omitempty"`
	AliasedPointSizeRange        []float64 `json:"ALIASED_POINT_SIZE_RANGE,omitempty"` // [min,max]
	AliasedLineWidthRange        []float64 `json:"ALIASED_LINE_WIDTH_RANGE,omitempty"` // [min,max]
	// WebGL2 / GLES3
	Max3DTextureSize             *int64 `json:"MAX_3D_TEXTURE_SIZE,omitempty"`
	MaxArrayTextureLayers        *int64 `json:"MAX_ARRAY_TEXTURE_LAYERS,omitempty"`
	MaxColorAttachments          *int64 `json:"MAX_COLOR_ATTACHMENTS,omitempty"`
	MaxDrawBuffers               *int64 `json:"MAX_DRAW_BUFFERS,omitempty"`
	MaxSamples                   *int64 `json:"MAX_SAMPLES,omitempty"`
	MaxUniformBufferBindings     *int64 `json:"MAX_UNIFORM_BUFFER_BINDINGS,omitempty"`
	MaxUniformBlockSize          *int64 `json:"MAX_UNIFORM_BLOCK_SIZE,omitempty"` // int64 参数
	MaxVertexUniformComponents   *int64 `json:"MAX_VERTEX_UNIFORM_COMPONENTS,omitempty"`
	MaxFragmentUniformComponents *int64 `json:"MAX_FRAGMENT_UNIFORM_COMPONENTS,omitempty"`
	MaxVertexOutputComponents    *int64 `json:"MAX_VERTEX_OUTPUT_COMPONENTS,omitempty"`
	MaxFragmentInputComponents   *int64 `json:"MAX_FRAGMENT_INPUT_COMPONENTS,omitempty"`
	MaxElementIndex              *int64 `json:"MAX_ELEMENT_INDEX,omitempty"` // int64 参数
	MaxCombinedUniformBlocks     *int64 `json:"MAX_COMBINED_UNIFORM_BLOCKS,omitempty"`
	MaxVertexUniformBlocks       *int64 `json:"MAX_VERTEX_UNIFORM_BLOCKS,omitempty"`
	MaxFragmentUniformBlocks     *int64 `json:"MAX_FRAGMENT_UNIFORM_BLOCKS,omitempty"`
	MaxTextureLodBias            *float64 `json:"MAX_TEXTURE_LOD_BIAS,omitempty"`
	MaxElementsVertices          *int64 `json:"MAX_ELEMENTS_VERTICES,omitempty"`
	MaxElementsIndices           *int64 `json:"MAX_ELEMENTS_INDICES,omitempty"`
	MaxProgramTexelOffset        *int64 `json:"MAX_PROGRAM_TEXEL_OFFSET,omitempty"`
	MinProgramTexelOffset        *int64 `json:"MIN_PROGRAM_TEXEL_OFFSET,omitempty"`
	// 着色器精度：键 "<VERTEX|FRAGMENT>_<LOW|MEDIUM|HIGH>_<FLOAT|INT>" → [rangeMin, rangeMax, precision]
	Precision map[string][]int32 `json:"precision,omitempty"`
}

// GL 枚举常量
const (
	glMaxTextureSize              = 0x0D33
	glMaxCubeMapTextureSize       = 0x851C
	glMaxRenderbufferSize         = 0x84E8
	glMaxViewportDims             = 0x0D3A
	glMaxVertexAttribs            = 0x8869
	glMaxVertexUniformVectors     = 0x8DFB
	glMaxFragmentUniformVectors   = 0x8DFD
	glMaxVaryingVectors           = 0x8DFC
	glMaxTextureImageUnits        = 0x8872
	glMaxVertexTextureImageUnits  = 0x8B4C
	glMaxCombinedTextureImageUnits = 0x8B4D
	glMaxTextureMaxAnisotropy     = 0x84FF
	glAliasedPointSizeRange       = 0x846D
	glAliasedLineWidthRange       = 0x846E
	glMax3DTextureSize            = 0x8073
	glMaxArrayTextureLayers       = 0x88FF
	glMaxColorAttachments         = 0x8CDF
	glMaxDrawBuffers              = 0x8824
	glMaxSamples                  = 0x8D57
	glMaxUniformBufferBindings    = 0x8A2F
	glMaxUniformBlockSize         = 0x8A30
	glMaxVertexUniformComponents  = 0x8B4A
	glMaxFragmentUniformComponents = 0x8B49
	glMaxVertexOutputComponents   = 0x9122
	glMaxFragmentInputComponents  = 0x9125
	glMaxElementIndex             = 0x8D6B
	glMaxCombinedUniformBlocks    = 0x8A2E
	glMaxVertexUniformBlocks      = 0x8A2B
	glMaxFragmentUniformBlocks    = 0x8A2D
	glMaxTextureLodBias           = 0x84FD
	glMaxElementsVertices         = 0x80E8
	glMaxElementsIndices          = 0x80E9
	glMaxProgramTexelOffset       = 0x8905
	glMinProgramTexelOffset       = 0x8904
)

// 精度键的枚举映射
var glShaderTypeEnum = map[string]uint32{"VERTEX": 0x8B31, "FRAGMENT": 0x8B30}
var glPrecTypeEnum = map[string]uint32{
	"LOW_FLOAT": 0x8DF0, "MEDIUM_FLOAT": 0x8DF1, "HIGH_FLOAT": 0x8DF2,
	"LOW_INT": 0x8DF3, "MEDIUM_INT": 0x8DF4, "HIGH_INT": 0x8DF5,
}

// 板子 Mali-G610 直连 GLES3.2 数值上限（zz-gl 现 shim 下 pp-glinfo 实测，2026-12-10；= clamp 安全上限）。
// 回报值绝不超过这里的数——超了 App 申请真资源会失败/黑屏（踩坑 #247）。
const (
	maliMaxTextureSize              = 16383
	maliMaxCubeMapTextureSize       = 16383
	maliMaxRenderbufferSize         = 16383
	maliMaxViewportDim              = 16383
	maliMaxVertexAttribs            = 32
	maliMaxVertexUniformVectors     = 4096
	maliMaxFragmentUniformVectors   = 4096
	maliMaxVaryingVectors           = 31
	maliMaxTextureImageUnits        = 64
	maliMaxVertexTextureImageUnits  = 64
	maliMaxCombinedTextureImageUnits = 384
	maliMaxTextureMaxAnisotropy     = 16.0
	maliAliasedPointMax             = 1024.0
	maliAliasedLineMax              = 4095.9375
	maliMax3DTextureSize            = 16383
	maliMaxArrayTextureLayers       = 4096
	maliMaxColorAttachments         = 8
	maliMaxDrawBuffers              = 8
	maliMaxSamples                  = 4
	maliMaxUniformBufferBindings    = 216
	maliMaxUniformBlockSize         = 65536
	maliMaxVertexUniformComponents  = 16384
	maliMaxFragmentUniformComponents = 16384
	maliMaxVertexOutputComponents   = 128
	maliMaxFragmentInputComponents  = 124
	maliMaxElementIndex             = 2147483647
	maliMaxCombinedUniformBlocks    = 216
	maliMaxVertexUniformBlocks      = 36
	maliMaxFragmentUniformBlocks    = 36
	maliMaxTextureLodBias           = 255.99609375
	maliMaxElementsVertices         = 16777216
	maliMaxElementsIndices          = 16777216
	maliMaxProgramTexelOffset       = 7
	maliMinProgramTexelOffset       = -8
)

// cfg 记录 kind
const (
	kindInt   = 1
	kindIvec2 = 2
	kindFloat = 3
	kindFvec2 = 4
	kindInt64 = 5
)

// numTableBuilder 累积 PPGLNUM1 的数值记录和精度记录。
type numTableBuilder struct {
	recs  []byte
	nrec  int
	precs []byte
	nprec int
}

func le32(v uint32) []byte { b := make([]byte, 4); binary.LittleEndian.PutUint32(b, v); return b }
func le64(v uint64) []byte { b := make([]byte, 8); binary.LittleEndian.PutUint64(b, v); return b }

// addInt 加一条标量 int / int64 记录（kind 决定 shim 用 glGetIntegerv 还是 Integer64v 的自然类型；两条路都读得到）。
func (b *numTableBuilder) addInt(pname uint32, v int64, kind byte) {
	if b.nrec >= 128 {
		return
	}
	rec := make([]byte, 24)
	copy(rec[0:], le32(pname))
	rec[4] = kind
	copy(rec[8:], le64(uint64(v)))
	b.recs = append(b.recs, rec...)
	b.nrec++
}

// addIvec2 加一条 int 二元组记录（MAX_VIEWPORT_DIMS）。
func (b *numTableBuilder) addIvec2(pname uint32, v0, v1 int64) {
	if b.nrec >= 128 {
		return
	}
	rec := make([]byte, 24)
	copy(rec[0:], le32(pname))
	rec[4] = kindIvec2
	copy(rec[8:], le64(uint64(v0)))
	copy(rec[16:], le64(uint64(v1)))
	b.recs = append(b.recs, rec...)
	b.nrec++
}

// addFloat 加一条标量 float 记录（float 的 32 位 IEEE 位型存在 slot 低 4 字节）。
func (b *numTableBuilder) addFloat(pname uint32, v float64) {
	if b.nrec >= 128 {
		return
	}
	rec := make([]byte, 24)
	copy(rec[0:], le32(pname))
	rec[4] = kindFloat
	copy(rec[8:], le32(math.Float32bits(float32(v))))
	b.recs = append(b.recs, rec...)
	b.nrec++
}

// addFvec2 加一条 float 二元组记录（ALIASED_*_RANGE）。
func (b *numTableBuilder) addFvec2(pname uint32, v0, v1 float64) {
	if b.nrec >= 128 {
		return
	}
	rec := make([]byte, 24)
	copy(rec[0:], le32(pname))
	rec[4] = kindFvec2
	copy(rec[8:], le32(math.Float32bits(float32(v0))))
	copy(rec[16:], le32(math.Float32bits(float32(v1))))
	b.recs = append(b.recs, rec...)
	b.nrec++
}

func (b *numTableBuilder) addPrec(st, pt uint32, r0, r1, p int32) {
	if b.nprec >= 16 {
		return
	}
	rec := make([]byte, 20)
	copy(rec[0:], le32(st))
	copy(rec[4:], le32(pt))
	copy(rec[8:], le32(uint32(r0)))
	copy(rec[12:], le32(uint32(r1)))
	copy(rec[16:], le32(uint32(p)))
	b.precs = append(b.precs, rec...)
	b.nprec++
}

func minI(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
func maxI(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// emitInt clamp 到 Mali 上限（普通上限参数取 min，绝不报高）后写一条 int 记录。
func (b *numTableBuilder) emitInt(p *int64, pname uint32, mali int64) {
	if p != nil {
		b.addInt(pname, minI(*p, mali), kindInt)
	}
}
func (b *numTableBuilder) emitInt64(p *int64, pname uint32, mali int64) {
	if p != nil {
		b.addInt(pname, minI(*p, mali), kindInt64)
	}
}
func (b *numTableBuilder) emitFloat(p *float64, pname uint32, mali float64) {
	if p != nil {
		b.addFloat(pname, minF(*p, mali))
	}
}

// buildGLNumTable 把 clamp 后的真机数值拼成 PPGLNUM1 的 body（不含标记/开关，从 nrec 字节起）。
// 返回 nil 表示没有任何可写的参数（调用方据此不开数值伪装）。
func buildGLNumTable(g *GLParams) []byte {
	if g == nil {
		return nil
	}
	b := &numTableBuilder{}
	// 普通上限整数：一律 min(目标, Mali)
	b.emitInt(g.MaxTextureSize, glMaxTextureSize, maliMaxTextureSize)
	b.emitInt(g.MaxCubeMapTextureSize, glMaxCubeMapTextureSize, maliMaxCubeMapTextureSize)
	b.emitInt(g.MaxRenderbufferSize, glMaxRenderbufferSize, maliMaxRenderbufferSize)
	if len(g.MaxViewportDims) == 2 {
		b.addIvec2(glMaxViewportDims, minI(g.MaxViewportDims[0], maliMaxViewportDim), minI(g.MaxViewportDims[1], maliMaxViewportDim))
	}
	b.emitInt(g.MaxVertexAttribs, glMaxVertexAttribs, maliMaxVertexAttribs)
	b.emitInt(g.MaxVertexUniformVectors, glMaxVertexUniformVectors, maliMaxVertexUniformVectors)
	b.emitInt(g.MaxFragmentUniformVectors, glMaxFragmentUniformVectors, maliMaxFragmentUniformVectors)
	b.emitInt(g.MaxVaryingVectors, glMaxVaryingVectors, maliMaxVaryingVectors)
	b.emitInt(g.MaxTextureImageUnits, glMaxTextureImageUnits, maliMaxTextureImageUnits)
	b.emitInt(g.MaxVertexTextureImageUnits, glMaxVertexTextureImageUnits, maliMaxVertexTextureImageUnits)
	b.emitInt(g.MaxCombinedTextureImageUnits, glMaxCombinedTextureImageUnits, maliMaxCombinedTextureImageUnits)
	b.emitFloat(g.MaxTextureMaxAnisotropy, glMaxTextureMaxAnisotropy, maliMaxTextureMaxAnisotropy)
	if len(g.AliasedPointSizeRange) == 2 {
		b.addFvec2(glAliasedPointSizeRange, g.AliasedPointSizeRange[0], minF(g.AliasedPointSizeRange[1], maliAliasedPointMax))
	}
	if len(g.AliasedLineWidthRange) == 2 {
		b.addFvec2(glAliasedLineWidthRange, g.AliasedLineWidthRange[0], minF(g.AliasedLineWidthRange[1], maliAliasedLineMax))
	}
	b.emitInt(g.Max3DTextureSize, glMax3DTextureSize, maliMax3DTextureSize)
	b.emitInt(g.MaxArrayTextureLayers, glMaxArrayTextureLayers, maliMaxArrayTextureLayers)
	b.emitInt(g.MaxColorAttachments, glMaxColorAttachments, maliMaxColorAttachments)
	b.emitInt(g.MaxDrawBuffers, glMaxDrawBuffers, maliMaxDrawBuffers)
	b.emitInt(g.MaxSamples, glMaxSamples, maliMaxSamples)
	b.emitInt(g.MaxUniformBufferBindings, glMaxUniformBufferBindings, maliMaxUniformBufferBindings)
	b.emitInt64(g.MaxUniformBlockSize, glMaxUniformBlockSize, maliMaxUniformBlockSize)
	b.emitInt(g.MaxVertexUniformComponents, glMaxVertexUniformComponents, maliMaxVertexUniformComponents)
	b.emitInt(g.MaxFragmentUniformComponents, glMaxFragmentUniformComponents, maliMaxFragmentUniformComponents)
	b.emitInt(g.MaxVertexOutputComponents, glMaxVertexOutputComponents, maliMaxVertexOutputComponents)
	b.emitInt(g.MaxFragmentInputComponents, glMaxFragmentInputComponents, maliMaxFragmentInputComponents)
	b.emitInt64(g.MaxElementIndex, glMaxElementIndex, maliMaxElementIndex)
	b.emitInt(g.MaxCombinedUniformBlocks, glMaxCombinedUniformBlocks, maliMaxCombinedUniformBlocks)
	b.emitInt(g.MaxVertexUniformBlocks, glMaxVertexUniformBlocks, maliMaxVertexUniformBlocks)
	b.emitInt(g.MaxFragmentUniformBlocks, glMaxFragmentUniformBlocks, maliMaxFragmentUniformBlocks)
	b.emitFloat(g.MaxTextureLodBias, glMaxTextureLodBias, maliMaxTextureLodBias)
	b.emitInt(g.MaxElementsVertices, glMaxElementsVertices, maliMaxElementsVertices)
	b.emitInt(g.MaxElementsIndices, glMaxElementsIndices, maliMaxElementsIndices)
	b.emitInt(g.MaxProgramTexelOffset, glMaxProgramTexelOffset, maliMaxProgramTexelOffset)
	// MIN_PROGRAM_TEXEL_OFFSET 是「下限能力」：越负越强，不能报得比板子更负 → 取 max(目标, Mali下限)
	if g.MinProgramTexelOffset != nil {
		b.addInt(glMinProgramTexelOffset, maxI(*g.MinProgramTexelOffset, maliMinProgramTexelOffset), kindInt)
	}
	// 着色器精度（真机录到才写；一般各家 highp 都是 127,127,23，差异在 int，先不 clamp）
	for key, v := range g.Precision {
		if len(v) != 3 {
			continue
		}
		parts := strings.SplitN(key, "_", 2)
		if len(parts) != 2 {
			continue
		}
		st, ok1 := glShaderTypeEnum[parts[0]]
		pt, ok2 := glPrecTypeEnum[parts[1]]
		if ok1 && ok2 {
			b.addPrec(st, pt, v[0], v[1], v[2])
		}
	}
	if b.nrec == 0 && b.nprec == 0 {
		return nil
	}
	// body：nrec(1) + 记录 + nprec(1) + 精度记录
	out := make([]byte, 0, 2+len(b.recs)+len(b.precs))
	out = append(out, byte(b.nrec))
	out = append(out, b.recs...)
	out = append(out, byte(b.nprec))
	out = append(out, b.precs...)
	return out
}

// patchGLNum 把数值表写进转接库的 "PPGLNUM1" 区：标记(8) 开关(1) 后接 buildGLNumTable 的 body。
// g 为空、或没有任何可写参数时，保持开关 0（shim 透传）。返回是否真的写了。
func patchGLNum(lib []byte, g *GLParams) ([]byte, bool) {
	body := buildGLNumTable(g)
	if body == nil {
		return lib, false
	}
	const size = 8192
	i := bytes.Index(lib, []byte("PPGLNUM1"))
	if i < 0 || i+size > len(lib) {
		return lib, false // 老 shim 没这块，跳过（不影响显卡名伪装）
	}
	if 9+len(body) > size {
		return lib, false // 放不下（不该发生，参数数量固定）
	}
	out := append([]byte{}, lib...)
	area := out[i+8 : i+size]
	for k := range area {
		area[k] = 0
	}
	area[0] = 1 // 开关
	copy(area[1:], body)
	return out, true
}

// resolveGLParams 取机型要写的数值参数：优先用机型包里录的真机值（import 时 pp-glinfo 录的，最准），
// 没有就按显卡族兜底（embedded 表，见 adrenoGLParams）。都没有返回 nil → 不开数值伪装（透传）。
func resolveGLParams(m *Model) *GLParams {
	if m == nil || m.GPU == nil {
		return nil
	}
	if m.GPU.GLParams != nil {
		return m.GPU.GLParams
	}
	return fallbackGLParams(m.GPU.Renderer)
}

// fallbackGLParams 按显卡名兜底：没录真机数值时，按显卡族给一套已知的代表值（clamp 后写）。
// 目前只有 Adreno 6xx/7xx/8xx（高通这几代 GL 数值上限几乎一致，以 Adreno 740 真机 gpuinfo.org 报告为准）。
// 认不出的显卡族返回 nil（宁可留 Mali 残留，也不凭空编错值）。
func fallbackGLParams(renderer string) *GLParams {
	r := strings.ToLower(renderer)
	if strings.Contains(r, "adreno") && adrenoSevenEra(r) {
		return &adrenoGLParams
	}
	return nil
}

// adrenoSevenEra 认 Adreno 6xx/7xx/8xx（三位数、首位 6/7/8）。
func adrenoSevenEra(r string) bool {
	for i := 0; i+2 < len(r); i++ {
		if r[i] >= '6' && r[i] <= '8' && r[i+1] >= '0' && r[i+1] <= '9' && r[i+2] >= '0' && r[i+2] <= '9' {
			// 前一个字符不是数字（避免匹配到更长的数里）
			if i == 0 || r[i-1] < '0' || r[i-1] > '9' {
				return true
			}
		}
	}
	return false
}

func i64p(v int64) *int64     { return &v }
func f64p(v float64) *float64 { return &v }

// adrenoGLParams Adreno 6xx/7xx/8xx 代表数值（Adreno 740 真机，opengles.gpuinfo.org 报告 id=8388）。
// 只填有把握的整数上限；ALIASED_*_RANGE 和着色器精度 gpuinfo 没收录、又没验证真值，留空 → 那几项透传（残留 Mali，
// 导入真高通机时由 pp-glinfo 录全）。所有值写进 cfg 前还会再 clamp 到板子 Mali 上限。
var adrenoGLParams = GLParams{
	MaxTextureSize:               i64p(16384),
	MaxCubeMapTextureSize:        i64p(16384),
	MaxRenderbufferSize:          i64p(16384),
	MaxViewportDims:              []int64{16384, 16384},
	MaxVertexAttribs:             i64p(32),
	MaxVertexUniformVectors:      i64p(256),
	MaxFragmentUniformVectors:    i64p(256),
	MaxVaryingVectors:            i64p(31),
	MaxTextureImageUnits:         i64p(16),
	MaxVertexTextureImageUnits:   i64p(16),
	MaxCombinedTextureImageUnits: i64p(96),
	Max3DTextureSize:             i64p(2048),
	MaxArrayTextureLayers:        i64p(2048),
	MaxColorAttachments:          i64p(8),
	MaxDrawBuffers:               i64p(8),
	MaxSamples:                   i64p(4),
	MaxUniformBufferBindings:     i64p(84),
	MaxUniformBlockSize:          i64p(65536),
	MaxVertexUniformComponents:   i64p(1024),
	MaxFragmentUniformComponents: i64p(1024),
	MaxVertexOutputComponents:    i64p(128),
	MaxFragmentInputComponents:   i64p(128),
	MaxElementIndex:              i64p(2147483647),
	MaxCombinedUniformBlocks:     i64p(84),
	MaxVertexUniformBlocks:       i64p(14),
	MaxFragmentUniformBlocks:     i64p(14),
	MaxTextureLodBias:            f64p(16),
	MaxElementsVertices:          i64p(2147483647),
	MaxElementsIndices:           i64p(2147483647),
	MaxProgramTexelOffset:        i64p(7),
	MinProgramTexelOffset:        i64p(-8),
}
