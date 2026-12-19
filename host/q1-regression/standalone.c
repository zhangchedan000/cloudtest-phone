/* Android arm64, standalone EGL client. Same lower-left origin and chart as Main.java.
 * No Activity, no injected libraries, no dependence on profile names. */
extern void *eglGetDisplay(void *);
extern unsigned eglInitialize(void *, int *, int *);
extern unsigned eglChooseConfig(void *, const int *, void **, int, int *);
extern void *eglCreateContext(void *, void *, void *, const int *);
extern void *eglCreatePbufferSurface(void *, void *, const int *);
extern unsigned eglMakeCurrent(void *, void *, void *, void *);
extern unsigned eglDestroySurface(void *, void *);
extern unsigned eglDestroyContext(void *, void *);
extern unsigned eglTerminate(void *);
extern const char *glGetString(unsigned);
extern void glGetIntegerv(unsigned, int *);
extern void glDisable(unsigned);
extern void glEnable(unsigned);
extern void glScissor(int, int, int, int);
extern void glClearColor(float, float, float, float);
extern void glClear(unsigned);
extern void glReadPixels(int, int, int, int, unsigned, unsigned, void *);
extern unsigned glGetError(void);
extern int printf(const char *, ...);
extern void exit(int);

enum { size = 128, half = size/2 };
typedef unsigned char frame[size * size][4];
static frame a, b, c;
static const unsigned char colors[4][4] = {
    {43,96,177,255}, {210,121,42,255}, {83,157,64,255}, {192,162,220,255}
};

static void fail(const char *stage) {
    printf("{\"failure\":\"%s\"}\n", stage);
    exit(0); /* Distinguish a reported failure from a crash or exec failure. */
}

static void draw(frame pixels, int control) {
    glDisable(0x0bd0); /* DITHER */
    glEnable(0x0c11);  /* SCISSOR_TEST */
    for (int i=0; i<4; ++i) {
        const unsigned char *v = colors[i];
        glScissor((i%2)*half, (i/2)*half, half, half);
        glClearColor(v[0]/255.f, v[1]/255.f, v[2]/255.f, 1);
        glClear(0x4000);
    }
    if (control) {
        glScissor(18,31,1,1);
        glClearColor(44/255.f,96/255.f,177/255.f,1);
        glClear(0x4000);
    }
    glReadPixels(0,0,size,size,0x1908,0x1401,pixels); /* RGBA, UNSIGNED_BYTE */
    if (glGetError()) fail("readback");
}

static void string(const char *s) {
    printf("\"");
    for (int i=0; s && s[i] && i<128; i++) {
        unsigned char ch=s[i];
        if (ch=='"' || ch=='\\') printf("\\");
        printf("%c", ch<32 || ch>126 ? '?' : ch);
    }
    printf("\"");
}

void _start(void) {
    const int cfg[]={0x3033,1,0x3040,4,0x3024,8,0x3023,8,0x3022,8,0x3021,8,0x3038};
    const int attrs[]={0x3098,2,0x3038}, dims[]={0x3057,size,0x3056,size,0x3038};
    int count=0, limit=0;
    void *d=eglGetDisplay(0), *config=0;
    if (!d || !eglInitialize(d,0,0)) fail("initialize");
    if (!eglChooseConfig(d,cfg,&config,1,&count) || !count) fail("config");
    void *ctx=eglCreateContext(d,config,0,attrs);
    if (!ctx) fail("context");
    void *s=eglCreatePbufferSurface(d,config,dims);
    if (!s || !eglMakeCurrent(d,s,s,ctx)) fail("surface");
    glGetIntegerv(0x0d33,&limit);
    const char *renderer=glGetString(0x1f01), *version=glGetString(0x1f02);
    if (!renderer || !version || glGetError()) fail("query");
    draw(a,0); draw(b,0); draw(c,1);
    int different=0, changed=0, errors=0, control=0;
    for (int i=0; i<size*size; i++) {
        int x=i%size, y=i/size, max=0;
        for (int j=0; j<4; j++) {
            int delta=a[i][j]-colors[x/half+2*(y/half)][j];
            if (delta<0) delta=-delta;
            if (delta>max) max=delta;
            changed+=a[i][j]!=b[i][j];
            int diff=c[i][j]-a[i][j];
            if (diff) {
                if (x==18 && y==31 && !j && (diff==1 || diff==-1)) control++;
                else errors++;
            }
        }
        different+=max>0;
        errors+=max>1;
    }
    printf("{\"renderer\":"); string(renderer);
    printf(",\"version\":"); string(version);
    printf(",\"pixels\":%d,\"maxTexture\":%d,\"different\":%d,\"changed\":%d,"
           "\"errors\":%d,\"control\":%d}\n", size*size,limit,different,changed,errors,control);
    eglMakeCurrent(d,0,0,0);
    eglDestroySurface(d,s);
    eglDestroyContext(d,ctx);
    eglTerminate(d);
    exit(0);
}
