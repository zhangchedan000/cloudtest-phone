/* Linux host harness. Only the loader, process name and GPU calls are
 * simulated. libc, the environment, process/thread IDs and fork are real. */
#define _GNU_SOURCE
#define dlopen test_dlopen
#define dlsym test_dlsym
#define open test_open
#define read test_read
#define close test_close
#include "../../image/glshim/pp_glshim.c"
#undef open
#undef read
#undef close
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <sys/wait.h>

static const char *process = "zygote64";
static const char *key = "Q1_GLES_GRID_V1";
static unsigned char frame[128 * 128 * 4];
static int pbo;

void *test_dlopen(const char *name, int flags) { return 0; }
void *test_dlsym(void *handle, const char *name) { return 0; }
int test_open(const char *path, int flags, ...) { return 1; }
long test_read(int fd, void *buf, unsigned long n) {
    size_t bytes = strlen(process) + 1;
    assert(bytes <= n);
    memcpy(buf, process, bytes);
    return (long)bytes;
}
int test_close(int fd) { return 0; }

static const GLubyte *version(GLenum name) {
    return (const GLubyte *)"OpenGL ES 3.2";
}
static void pack(GLenum name, GLint *v) { *v = (name == 0x88ED) ? pbo : 0; }
static void read_frame(GLint x, GLint y, GLsizei w, GLsizei h, GLenum fmt, GLenum type, void *buf) {
    memset(buf, 64, sizeof(frame));
}
static void enable_grid(void) {
    char value[64];
    snprintf(value, sizeof(value), "%d:%d", getpid(), gettid());
    assert(!setenv(key, value, 1));
}
static void sample(int width, int active) {
    glReadPixels(0, 0, width, 128, GL_RGBA, GL_UNSIGNED_BYTE, frame);
    for (int j=0; j<(int)sizeof(frame); j++) {
        int grid = j%32 == 16 && (j/512)%8 == 4;
        assert(frame[j] == 64 + (active && grid));
    }
}
int main(void) {
    process = "./q1-gles-arm64"; assert(!proc_is_app());
    process = "dir/a.b"; assert(!proc_is_app());
    process = "zygote64";
    pp_glpert_cfg[8] = 1;
    pp_glpert_cfg[9] = 1;
    init();
    assert(inited && !pert_on);
    real_readPixels = read_frame;
    real_getString = version;
    real_getIntegerv = pack;
    enable_grid();
    sample(128, 0);
    int child = fork();
    assert(child >= 0);
    if (!child) {
        process = "test.qphone.qa";
        assert(init_pid != getpid());
        sample(128, 0); /* inherited request */
        assert(!setenv(key, "123456789123456789:3", 1));
        sample(128, 0);
        enable_grid();
        sample(128, 1);
        sample(128, 1);
        sample(127, 0);
        pbo = 1; sample(128, 0); pbo = 0;
        process = "test.qphone.qa.other"; sample(128, 0);
        process = "test.qphone.qa";
        assert(!unsetenv(key));
        sample(128, 0);
        _exit(0);
    }
    int status;
    assert(waitpid(child, &status, 0) == child);
    assert(WIFEXITED(status) && WEXITSTATUS(status) == 0);
    sample(128, 0);
    puts("fork isolation, grid and recovery passed");
    return 0;
}
