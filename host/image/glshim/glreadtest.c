// 测试用（踩坑 #196）：建离屏 GL 上下文，画一张确定性图案，glReadPixels 读回，打印读回像素的 FNV 哈希。
// 验 glReadPixels 指纹扰动：绝对路径跑（/data/local/tmp/pp-glreadtest）= 原生进程不扰动；相对路径跑（./pp-glreadtest）
// = 进程名含 '.' 被 shim 当 App、扰动生效。两者哈希不同 → 扰动真生效；同跑法两次哈希一样 → 确定性稳定。
typedef void *EGLDisplay, *EGLConfig, *EGLContext, *EGLSurface;
typedef int EGLint;
typedef unsigned int GLenum;
typedef unsigned char u8;
extern EGLDisplay eglGetDisplay(void *);
extern unsigned eglInitialize(EGLDisplay, EGLint *, EGLint *);
extern unsigned eglChooseConfig(EGLDisplay, const EGLint *, EGLConfig *, EGLint, EGLint *);
extern EGLContext eglCreateContext(EGLDisplay, EGLConfig, EGLContext, const EGLint *);
extern EGLSurface eglCreatePbufferSurface(EGLDisplay, EGLConfig, const EGLint *);
extern unsigned eglMakeCurrent(EGLDisplay, EGLSurface, EGLSurface, EGLContext);
extern void glViewport(int, int, int, int);
extern void glEnable(GLenum);
extern void glScissor(int, int, int, int);
extern void glClearColor(float, float, float, float);
extern void glClear(GLenum);
extern void glFinish(void);
extern void glReadPixels(int, int, int, int, GLenum, GLenum, void *);
extern int printf(const char *, ...);
extern void exit(int);

#define W 64
#define H 64
#define GL_COLOR_BUFFER_BIT 0x4000
#define GL_SCISSOR_TEST 0x0C11
#define GL_RGBA 0x1908
#define GL_UNSIGNED_BYTE 0x1401

static u8 px[W * H * 4];

static int run(void) {
	EGLDisplay d = eglGetDisplay(0);
	eglInitialize(d, 0, 0);
	EGLint ca[] = {0x3040, 0x40 /*ES3*/, 0x3033, 1 /*PBUFFER*/, 0x3024, 8, 0x3023, 8, 0x3022, 8, 0x3021, 8, 0x3038};
	EGLConfig c; EGLint n = 0;
	if (!eglChooseConfig(d, ca, &c, 1, &n) || n < 1) { printf("no config\n"); return 1; }
	EGLint sa[] = {0x3057, W, 0x3056, H, 0x3038};
	EGLSurface s = eglCreatePbufferSurface(d, c, sa);
	EGLint xa[] = {0x3098, 3, 0x3038};
	EGLContext x = eglCreateContext(d, c, 0, xa);
	if (!x || !eglMakeCurrent(d, s, s, x)) { printf("no context\n"); return 1; }
	/* 画确定性图案：整屏一个底色，再用 scissor 涂几个不同颜色的方块（glClear 不需要着色器） */
	glViewport(0, 0, W, H);
	glClearColor(0.12f, 0.34f, 0.56f, 1.0f); glClear(GL_COLOR_BUFFER_BIT);
	glEnable(GL_SCISSOR_TEST);
	glScissor(4, 4, 20, 20);  glClearColor(0.90f, 0.10f, 0.20f, 1.0f); glClear(GL_COLOR_BUFFER_BIT);
	glScissor(30, 10, 25, 30); glClearColor(0.10f, 0.80f, 0.30f, 1.0f); glClear(GL_COLOR_BUFFER_BIT);
	glScissor(15, 40, 35, 18); glClearColor(0.70f, 0.70f, 0.05f, 1.0f); glClear(GL_COLOR_BUFFER_BIT);
	glFinish();
	glReadPixels(0, 0, W, H, GL_RGBA, GL_UNSIGNED_BYTE, px);
	/* FNV-1a 32 位哈希 + 统计非零字节（防读回全空也能看出来） */
	unsigned h = 2166136261u; int nz = 0;
	for (int i = 0; i < W * H * 4; i++) { h ^= px[i]; h *= 16777619u; if (px[i]) nz++; }
	printf("readpx_hash=%08x nonzero=%d first=%d,%d,%d,%d\n", h, nz, px[0], px[1], px[2], px[3]);
	return 0;
}

void _start(void) { exit(run()); }
