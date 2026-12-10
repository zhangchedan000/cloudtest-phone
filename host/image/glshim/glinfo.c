// 测试用：手机里建一个 GL 上下文，打印 App 能拿到的显卡字符串 + browserleaks 会读的全部 GL/GLES2/3 数值参数。
// 用途：①验证伪装档转接库；②在板子一致档(Mali)机上跑一遍 = 板子 Mali-G610 的数值基线(clamp 安全上限)。
// adb shell 里跑：/data/local/tmp/pp-glinfo
typedef void *EGLDisplay, *EGLConfig, *EGLContext, *EGLSurface;
typedef int EGLint;
typedef unsigned int GLenum;
extern EGLDisplay eglGetDisplay(void *);
extern unsigned eglInitialize(EGLDisplay, EGLint *, EGLint *);
extern unsigned eglChooseConfig(EGLDisplay, const EGLint *, EGLConfig *, EGLint, EGLint *);
extern EGLContext eglCreateContext(EGLDisplay, EGLConfig, EGLContext, const EGLint *);
extern EGLSurface eglCreatePbufferSurface(EGLDisplay, EGLConfig, const EGLint *);
extern unsigned eglMakeCurrent(EGLDisplay, EGLSurface, EGLSurface, EGLContext);
extern const char *glGetString(GLenum);
extern const char *glGetStringi(GLenum, unsigned);
extern void glGetIntegerv(GLenum, int *);
extern void glGetFloatv(GLenum, float *);
extern void glGetInteger64v(GLenum, long long *);
extern void glGetShaderPrecisionFormat(GLenum, GLenum, int *, int *);
extern int printf(const char *, ...);
extern void exit(int);

/* 一个整数 */
static void pi(const char *n, GLenum e) { int v = 0; glGetIntegerv(e, &v); printf("%s=%d\n", n, v); }
/* 两个整数（视口尺寸等） */
static void pi2(const char *n, GLenum e) { int v[2] = {0, 0}; glGetIntegerv(e, v); printf("%s=%d,%d\n", n, v[0], v[1]); }
/* 一个浮点 */
static void pf(const char *n, GLenum e) { float v = 0; glGetFloatv(e, &v); printf("%s=%g\n", n, v); }
/* 两个浮点（点大小 / 线宽范围） */
static void pf2(const char *n, GLenum e) { float v[2] = {0, 0}; glGetFloatv(e, v); printf("%s=%g,%g\n", n, (double)v[0], (double)v[1]); }
/* 64 位整数 */
static void pl(const char *n, GLenum e) { long long v = 0; glGetInteger64v(e, &v); printf("%s=%lld\n", n, v); }
/* 着色器精度：range[2] + precision */
static void pp(const char *n, GLenum sh, GLenum pr) { int r[2] = {0, 0}, p = 0; glGetShaderPrecisionFormat(sh, pr, r, &p); printf("%s=%d,%d,%d\n", n, r[0], r[1], p); }

static int run(void) {
	EGLDisplay d = eglGetDisplay(0);
	eglInitialize(d, 0, 0);
	EGLint ca[] = {0x3040 /*RENDERABLE_TYPE*/, 0x40 /*ES3*/, 0x3033 /*SURFACE_TYPE*/, 1 /*PBUFFER*/, 0x3038};
	EGLConfig c; EGLint n = 0;
	if (!eglChooseConfig(d, ca, &c, 1, &n) || n < 1) { printf("no config\n"); return 1; }
	EGLint sa[] = {0x3057, 16, 0x3056, 16, 0x3038};
	EGLSurface s = eglCreatePbufferSurface(d, c, sa);
	EGLint xa[] = {0x3098 /*CONTEXT_CLIENT_VERSION*/, 3, 0x3038};
	EGLContext x = eglCreateContext(d, c, 0, xa);
	if (!x || !eglMakeCurrent(d, s, s, x)) { printf("no context\n"); return 1; }

	int ne = 0; glGetIntegerv(0x821D, &ne);
	const char *e = glGetString(0x1F03); int len = 0; while (e && e[len]) len++;
	printf("vendor=%s\nrenderer=%s\nversion=%s\nglsl=%s\nnum_ext=%d\next_len=%d\next0=%s\n", glGetString(0x1F00), glGetString(0x1F01),
	       glGetString(0x1F02), glGetString(0x8B8C), ne, len, ne > 0 ? glGetStringi(0x1F03, 0) : "");

	printf("---PARAMS---\n");
	/* WebGL1 / GLES2 */
	pi("MAX_TEXTURE_SIZE", 0x0D33);
	pi("MAX_CUBE_MAP_TEXTURE_SIZE", 0x851C);
	pi("MAX_RENDERBUFFER_SIZE", 0x84E8);
	pi2("MAX_VIEWPORT_DIMS", 0x0D3A);
	pi("MAX_VERTEX_ATTRIBS", 0x8869);
	pi("MAX_VERTEX_UNIFORM_VECTORS", 0x8DFB);
	pi("MAX_FRAGMENT_UNIFORM_VECTORS", 0x8DFD);
	pi("MAX_VARYING_VECTORS", 0x8DFC);
	pi("MAX_TEXTURE_IMAGE_UNITS", 0x8872);
	pi("MAX_VERTEX_TEXTURE_IMAGE_UNITS", 0x8B4C);
	pi("MAX_COMBINED_TEXTURE_IMAGE_UNITS", 0x8B4D);
	pf2("ALIASED_POINT_SIZE_RANGE", 0x846D);
	pf2("ALIASED_LINE_WIDTH_RANGE", 0x846E);
	pf("MAX_TEXTURE_MAX_ANISOTROPY_EXT", 0x84FF);
	/* 着色器精度（browserleaks 列 Best Float 等） */
	pp("VS_HIGH_FLOAT", 0x8B31, 0x8DF2);
	pp("VS_MEDIUM_FLOAT", 0x8B31, 0x8DF1);
	pp("VS_LOW_FLOAT", 0x8B31, 0x8DF0);
	pp("VS_HIGH_INT", 0x8B31, 0x8DF5);
	pp("VS_MEDIUM_INT", 0x8B31, 0x8DF4);
	pp("VS_LOW_INT", 0x8B31, 0x8DF3);
	pp("FS_HIGH_FLOAT", 0x8B30, 0x8DF2);
	pp("FS_MEDIUM_FLOAT", 0x8B30, 0x8DF1);
	pp("FS_LOW_FLOAT", 0x8B30, 0x8DF0);
	pp("FS_HIGH_INT", 0x8B30, 0x8DF5);
	pp("FS_MEDIUM_INT", 0x8B30, 0x8DF4);
	pp("FS_LOW_INT", 0x8B30, 0x8DF3);
	/* WebGL2 / GLES3 */
	pi("MAX_3D_TEXTURE_SIZE", 0x8073);
	pi("MAX_ARRAY_TEXTURE_LAYERS", 0x88FF);
	pi("MAX_COLOR_ATTACHMENTS", 0x8CDF);
	pi("MAX_DRAW_BUFFERS", 0x8824);
	pi("MAX_SAMPLES", 0x8D57);
	pi("MAX_UNIFORM_BUFFER_BINDINGS", 0x8A2F);
	pl("MAX_UNIFORM_BLOCK_SIZE", 0x8A30);
	pi("MAX_VERTEX_UNIFORM_COMPONENTS", 0x8B4A);
	pi("MAX_FRAGMENT_UNIFORM_COMPONENTS", 0x8B49);
	pi("MAX_VERTEX_OUTPUT_COMPONENTS", 0x9122);
	pi("MAX_FRAGMENT_INPUT_COMPONENTS", 0x9125);
	pl("MAX_ELEMENT_INDEX", 0x8D6B);
	pi("MAX_COMBINED_UNIFORM_BLOCKS", 0x8A2E);
	pi("MAX_VERTEX_UNIFORM_BLOCKS", 0x8A2B);
	pi("MAX_FRAGMENT_UNIFORM_BLOCKS", 0x8A2D);
	pf("MAX_TEXTURE_LOD_BIAS", 0x84FD);
	pi("MAX_ELEMENTS_VERTICES", 0x80E8);
	pi("MAX_ELEMENTS_INDICES", 0x80E9);
	pi("MAX_PROGRAM_TEXEL_OFFSET", 0x8905);
	pi("MIN_PROGRAM_TEXEL_OFFSET", 0x8904);
	printf("---END---\n");
	return 0;
}

/* 不链 C 运行时（没有 NDK）：入口自己写，跑完 exit（libc 由动态链接器先初始化好） */
void _start(void) { exit(run()); }
