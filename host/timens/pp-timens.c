// pp-timens：单线程的小启动器，让安卓进到自己的时间命名空间（开机时长从 0 开始，踩坑 #49 / #132）。
//
// 为什么要它：unshare(CLONE_NEWTIME) 只把「以后的子进程」放进新命名空间，调用者自己还在旧的里面；内核规定这时
// 不许再建线程（clone CLONE_VM/CLONE_THREAD 返回 EINVAL）。主线内核在 exec 时会把进程切进新命名空间，
// 魔云腾 Q1 的 6.1.141 内核不会——exec 出来的安卓 init 一建线程就失败、开不了机（踩坑 #98）。
// setns() 进时间命名空间会把「自己」和「子进程」一起切过去，但要求调用者是单线程；管家是 Go 程序（天生多线程），
// 所以由它 exec 这个不依赖任何库的小程序：unshare → 写偏移 → setns 自己进去 → exec 安卓 init。
//
// 用法：pp-timens [--selinux=permissive|enforcing] [--cmdd=<管家程序>] <开机时长秒数> <程序> [参数...]
// 任何一步失败都照样 exec 程序（开机时长保持宿主机的，绝不因此开不了机）。
//
// --selinux（踩坑 #135）：先给这台手机加载安卓自己的 SELinux 规则，再启动安卓。
// 容器版安卓的 init 跳过了加载规则这一步（手机里 getenforce = Disabled）；魔云腾 Q1 内核带 SELinux 命名空间，
// 容器里挂 selinuxfs 就是这台手机自己的一套，加载规则、开强制模式都不影响宿主机和别的手机。做的事和安卓
// init 的 selinux_setup 阶段一样：挂 selinuxfs → 把 /vendor/etc/selinux/precompiled_sepolicy 写进 load →
// 设模式。失败就照旧不开 SELinux 启动。
// 安卓 init 的第一阶段在真机上是「还没加载规则」时跑的（挂 /proc、建设备节点），这里规则已经加载了：
// 不能让它直接进 init 域（强制模式下 init 域不许做那些挂载，开不了机）。所以第一阶段从一块匿名内存（memfd）里
// 的 init 副本启动——这块内存没有 init_exec 标签，不触发切域，第一阶段留在 kernel 域（规则里设成只记录不拦截）；
// 它 exec /system/bin/init 进第二阶段时，按安卓规则 kernel 执行 init_exec 自动切到 init 域，和真机一样。
// --cmdd：加载完规则后拉起手机里的命令小助手（<管家程序> pp-cmdd /data/misc/.ppc/s，见 agent/internal/phonecmd），
// 它先给挂进来的文件补标签，补完往 fd 3 写一个字节，这边等到了（最多 60 秒）再启动安卓。
// 编译（arm64，不链接 libc）：sh host/timens/build.sh

#define SYS_dup3 24
#define SYS_mount 40
#define SYS_pipe2 59
#define SYS_read 63
#define SYS_ppoll 73
#define SYS_clone 220
#define SYS_sendfile 71
#define SYS_memfd_create 279
#define SYS_openat 56
#define SYS_fstat 80
#define SYS_munmap 215
#define SYS_mmap 222
#define SYS_close 57
#define SYS_write 64
#define SYS_exit 93
#define SYS_unshare 97
#define SYS_clock_gettime 113
#define SYS_execve 221
#define SYS_setns 268
#define AT_FDCWD (-100)
#define O_WRONLY 1
#define O_CLOEXEC 02000000
#define CLONE_NEWTIME 0x80
#define PROT_READ 1
#define MAP_PRIVATE 2

static long sc(long n, long a, long b, long c, long d) {
	register long x8 __asm__("x8") = n;
	register long x0 __asm__("x0") = a;
	register long x1 __asm__("x1") = b;
	register long x2 __asm__("x2") = c;
	register long x3 __asm__("x3") = d;
	__asm__ volatile("svc 0" : "+r"(x0) : "r"(x8), "r"(x1), "r"(x2), "r"(x3) : "memory");
	return x0;
}

struct ts { long sec, nsec; };

static long now(int clock) {
	struct ts t = {0, 0};
	sc(SYS_clock_gettime, clock, (long)&t, 0, 0);
	return t.sec;
}

static int slen(const char *s) { int n = 0; while (s[n]) n++; return n; }

static long atol10(const char *s) {
	long v = 0;
	while (*s >= '0' && *s <= '9') v = v * 10 + (*s++ - '0');
	return v;
}

// 把有符号整数写进 buf，返回写了几个字节
static int itoa10(long v, char *buf) {
	char tmp[24];
	int n = 0, neg = v < 0;
	unsigned long u = neg ? -(unsigned long)v : (unsigned long)v;
	do { tmp[n++] = '0' + u % 10; u /= 10; } while (u);
	int k = 0;
	if (neg) buf[k++] = '-';
	while (n) buf[k++] = tmp[--n];
	return k;
}

static int append(char *dst, int at, const char *s) {
	for (int i = 0; s[i]; i++) dst[at++] = s[i];
	return at;
}

static void say(const char *m) { sc(SYS_write, 2, (long)m, slen(m), 0); }

static long sc6(long n, long a, long b, long c, long d, long e, long f) {
	register long x8 __asm__("x8") = n;
	register long x0 __asm__("x0") = a;
	register long x1 __asm__("x1") = b;
	register long x2 __asm__("x2") = c;
	register long x3 __asm__("x3") = d;
	register long x4 __asm__("x4") = e;
	register long x5 __asm__("x5") = f;
	__asm__ volatile("svc 0" : "+r"(x0) : "r"(x8), "r"(x1), "r"(x2), "r"(x3), "r"(x4), "r"(x5) : "memory");
	return x0;
}

static int streq(const char *a, const char *b) {
	while (*a && *a == *b) a++, b++;
	return *a == *b;
}

// 往一个文件里写一串（整串写完返回 0）
static int put(const char *path, const char *buf, long n) {
	long fd = sc(SYS_openat, AT_FDCWD, (long)path, O_WRONLY | O_CLOEXEC, 0);
	if (fd < 0) return -1;
	long w = sc(SYS_write, fd, (long)buf, n, 0);
	sc(SYS_close, fd, 0, 0, 0);
	return w == n ? 0 : -1;
}

// 拉起命令小助手，等它补完标签
static void start_cmdd(const char *exe, char **envp) {
	int fds[2];
	if (sc(SYS_pipe2, (long)fds, O_CLOEXEC, 0, 0) != 0) { say("pp-timens: pipe failed\n"); return; }
	long pid = sc(SYS_clone, 17 /* SIGCHLD */, 0, 0, 0);
	if (pid == 0) {
		sc(SYS_dup3, fds[1], 3, 0, 0);  // 写端放到 fd 3（dup3 不带 O_CLOEXEC，exec 后还在）
		char *av[] = {(char *)exe, "pp-cmdd", "/data/misc/.ppc/s", 0};
		sc(SYS_execve, (long)exe, (long)av, (long)envp, 0);
		say("pp-timens: exec cmdd failed\n");
		sc(SYS_exit, 1, 0, 0, 0);
	}
	sc(SYS_close, fds[1], 0, 0, 0);
	if (pid < 0) { say("pp-timens: clone failed\n"); sc(SYS_close, fds[0], 0, 0, 0); return; }
	struct { int fd; short events, revents; } pfd = {fds[0], 1 /* POLLIN */, 0};
	struct ts to = {60, 0};
	char c;
	if (sc6(SYS_ppoll, (long)&pfd, 1, (long)&to, 0, 0, 0) == 1) sc(SYS_read, fds[0], (long)&c, 1, 0);
	else say("pp-timens: cmdd not ready in 60s\n");
	sc(SYS_close, fds[0], 0, 0, 0);
}

// 把程序复制进一块匿名内存，返回 "/proc/self/fd/N"（buf 里）；失败返回 0
static char *to_memfd(const char *path, char *buf) {
	long in = sc(SYS_openat, AT_FDCWD, (long)path, O_CLOEXEC, 0);
	if (in < 0) return 0;
	long st[16];
	if (sc(SYS_fstat, in, (long)st, 0, 0) != 0) { sc(SYS_close, in, 0, 0, 0); return 0; }
	long mfd = sc(SYS_memfd_create, (long)"init", 1 /* MFD_CLOEXEC */, 0, 0);
	if (mfd < 0) { sc(SYS_close, in, 0, 0, 0); return 0; }
	long left = st[6];
	while (left > 0) {
		long n = sc(SYS_sendfile, mfd, in, 0, left);
		if (n <= 0) break;
		left -= n;
	}
	sc(SYS_close, in, 0, 0, 0);
	if (left != 0) { sc(SYS_close, mfd, 0, 0, 0); return 0; }
	int k = append(buf, 0, "/proc/self/fd/");
	k += itoa10(mfd, buf + k);
	buf[k] = 0;
	return buf;
}

// 加载这台手机自己的 SELinux 规则。返回 0 = 成功
static int selinux_setup(int enforcing) {
	long r = sc6(SYS_mount, (long)"selinuxfs", (long)"/sys/fs/selinux", (long)"selinuxfs", 0, 0, 0);
	if (r != 0 && r != -16 /* EBUSY：已经挂了 */) { say("pp-timens: mount selinuxfs failed\n"); return -1; }
	long fd = sc(SYS_openat, AT_FDCWD, (long)"/vendor/etc/selinux/precompiled_sepolicy", O_CLOEXEC, 0);
	if (fd < 0) { say("pp-timens: no precompiled_sepolicy\n"); return -1; }
	long st[16];  // struct stat（arm64 128 字节），st_size 在偏移 48
	if (sc(SYS_fstat, fd, (long)st, 0, 0) != 0 || st[6] <= 0) { sc(SYS_close, fd, 0, 0, 0); return -1; }
	long size = st[6];
	long p = sc6(SYS_mmap, 0, size, PROT_READ, MAP_PRIVATE, fd, 0);
	sc(SYS_close, fd, 0, 0, 0);
	if (p < 0 && p > -4096) { say("pp-timens: mmap policy failed\n"); return -1; }
	r = put("/sys/fs/selinux/load", (const char *)p, size);
	sc(SYS_munmap, p, size, 0, 0);
	if (r != 0) { say("pp-timens: load policy failed\n"); return -1; }
	if (put("/sys/fs/selinux/enforce", enforcing ? "1" : "0", 1) != 0) say("pp-timens: set enforce failed\n");
	return 0;
}

void cmain(long *sp) {
	long argc = sp[0];
	char **argv = (char **)(sp + 1);
	char **envp = argv + argc + 1;
	int se = -1;  // -1 不动 SELinux，0 只记录不拦截，1 强制
	const char *cmdd = 0;
	while (argc > 1 && argv[1][0] == '-' && argv[1][1] == '-') {
		if (streq(argv[1], "--selinux=permissive")) se = 0;
		if (streq(argv[1], "--selinux=enforcing")) se = 1;
		const char *a = argv[1], *k = "--cmdd=";
		int i = 0;
		while (k[i] && a[i] == k[i]) i++;
		if (!k[i] && a[i]) cmdd = a + i;
		argv[1] = argv[0];  // 去掉这个选项
		argv++;
		argc--;
	}
	if (argc < 3) {
		say("usage: pp-timens <uptime-seconds> <program> [args...]\n");
		sc(SYS_exit, 2, 0, 0, 0);
	}
	long uptime = atol10(argv[1]);
	// 先拿住原来的时间命名空间：后面 setns 失败时退回去，免得卡在「子进程在新的、自己在旧的」——那样安卓建不了线程
	long old = sc(SYS_openat, AT_FDCWD, (long)"/proc/self/ns/time", O_CLOEXEC, 0);
	if (old >= 0 && sc(SYS_unshare, CLONE_NEWTIME, 0, 0, 0) == 0) {
		// 偏移 = 想要的开机时长 - 现在的值（CLOCK_MONOTONIC=1，CLOCK_BOOTTIME=7）
		char off[96];
		int n = 0;
		n = append(off, n, "monotonic ");
		n += itoa10(uptime - now(1), off + n);
		n = append(off, n, " 0\nboottime ");
		n += itoa10(uptime - now(7), off + n);
		n = append(off, n, " 0\n");
		long fd = sc(SYS_openat, AT_FDCWD, (long)"/proc/self/timens_offsets", O_WRONLY | O_CLOEXEC, 0);
		if (fd < 0 || sc(SYS_write, fd, (long)off, n, 0) != n) say("pp-timens: write timens_offsets failed\n");
		if (fd >= 0) sc(SYS_close, fd, 0, 0, 0);
		// 自己也进去（单线程才允许）：之后 exec 的安卓 init 和它建的线程都在新命名空间里
		long ns = sc(SYS_openat, AT_FDCWD, (long)"/proc/self/ns/time_for_children", O_CLOEXEC, 0);
		if (ns < 0 || sc(SYS_setns, ns, CLONE_NEWTIME, 0, 0) != 0) {
			say("pp-timens: setns(time) failed, back to host uptime\n");
			sc(SYS_setns, old, CLONE_NEWTIME, 0, 0);
		}
		if (ns >= 0) sc(SYS_close, ns, 0, 0, 0);
	} else {
		say("pp-timens: unshare(CLONE_NEWTIME) failed, keeping host uptime\n");
	}
	if (old >= 0) sc(SYS_close, old, 0, 0, 0);
	// SELinux 放在最后（时间命名空间那几步用的 /proc 文件不受规则影响）
	char mpath[32];
	const char *exe = argv[2];
	if (se >= 0) {
		if (selinux_setup(se) == 0) {
			if (cmdd) start_cmdd(cmdd, envp);
			// 第一阶段留在 kernel 域（见文件头）
			const char *m = to_memfd(argv[2], mpath);
			if (m) exe = m;
			else say("pp-timens: copy init to memfd failed\n");
		} else {
			say("pp-timens: SELinux not loaded, booting without it\n");
		}
	}
	sc(SYS_execve, (long)exe, (long)(argv + 2), (long)envp, 0);
	say("pp-timens: execve failed\n");
	sc(SYS_exit, 1, 0, 0, 0);
}

// 入口用纯汇编写（arm64 的 GCC 不认 naked，C 函数会先动 sp，拿不到内核放在栈顶的 argc/argv）
__asm__(".text\n.global _start\n.type _start, %function\n_start:\n\tmov x0, sp\n\tbl cmain\n\tbrk #0\n");
