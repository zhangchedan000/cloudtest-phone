// SPDX-License-Identifier: GPL-2.0
/*
 * pp_mnt：云手机里读到的挂载表不带容器痕迹（踩坑 #68）。
 *
 * App 能读 /proc/self/mountinfo、/proc/self/mounts（/proc/mounts 是指向它的链接），里面有 Docker 的 overlay
 * （lowerdir=/var/lib/containerd/...）、宿主机目录（/opt/prism-phone/...）、Docker 塞的 resolv.conf 等——一眼就是容器。
 * 容器里用 bind 遮不住（/proc/mounts 是链接，各进程读各自的），只能在内核里改。
 *
 * 做法：kretprobe 挂在内核输出这几个文件每一行的函数（show_mountinfo / show_vfsmnt / show_vfsstat）上。进入时记下这一行在
 * seq_file 缓冲区里的起点；返回时如果读的进程属于登记过的云手机（按 PID 命名空间认：安卓给每个 App 单开挂载命名空间，
 * 但不开 PID 命名空间，容器里所有进程都在同一个），就按 rewrite.h 的规则改写 / 删掉刚输出的这一行。
 * 只改读到的文字，不动真实的挂载；宿主机和别的容器读到的不变。另外 statfs() 返回的 overlay 类型号改成 ext4（和挂载表一致）；
 * /proc/net/tcp、udp 里删掉云手机自己的本机端口和 Docker 内置 DNS 那几行（踩坑 #77）。
 *
 * 管家开机后写 /proc/pp_mnt（只有 root 能写）：
 *     add <容器 init 的 pid>|<这台手机 /data 在宿主机上的目录>|<那块盘在挂载表里的名字，如 /dev/sda1>
 *     del <容器 init 的 pid>
 * 读 /proc/pp_mnt 看登记了几台。容器停了以后，它的 PID 命名空间在下次 add 时自动清掉。
 */
#include <linux/module.h>
#include <linux/kprobes.h>
#include <linux/proc_fs.h>
#include <linux/seq_file.h>
#include <linux/uaccess.h>
#include <linux/pid.h>
#include <linux/pid_namespace.h>
#include <linux/sched.h>
#include <linux/sched/task.h>
#include <linux/spinlock.h>
#include <linux/percpu.h>
#include <linux/string.h>
#include <linux/statfs.h>
#include <linux/cpumask.h>
#include <linux/cred.h>
#include <linux/uidgid.h>
#include <linux/errno.h>
#include <linux/timekeeping.h>
#include <linux/time_namespace.h>
#include <linux/input.h>
#include <linux/nsproxy.h>
#include <linux/nl80211.h>
#include <net/net_namespace.h>

#include "rewrite.h"

#define PP_SLOTS 128
#define PP_LINE_MAX 4096 /* /proc/stat 整文件要装下（多核时较大）*/
#define PP_DROP_MAX 16 /* 每次 add 最多顺手清掉几台已关的（引用在锁外放） */

struct pp_slot {
	struct pid_namespace *ns; /* 持有引用 */
	struct pp_cfg cfg;
};

static struct pp_slot slots[PP_SLOTS];
static DEFINE_RWLOCK(slots_lock);
static DEFINE_PER_CPU(char[PP_LINE_MAX], pp_buf);

/* PID 命名空间里的 init 退出后不再分配 pid（PIDNS_ADDING 被清掉）：手机已经关了 */
static bool pp_ns_dead(struct pid_namespace *ns)
{
#ifdef PIDNS_ADDING
	return !(READ_ONCE(ns->pid_allocated) & PIDNS_ADDING);
#else
	return false;
#endif
}

/* 调用时持有 slots_lock（读或写） */
static struct pp_slot *pp_find(struct pid_namespace *ns)
{
	int i;

	if (!ns || ns == &init_pid_ns)
		return NULL;
	for (i = 0; i < PP_SLOTS; i++)
		if (slots[i].ns == ns)
			return &slots[i];
	return NULL;
}

/* 读的进程看到的开机时长（秒）：宿主机 boottime + 它所在时间命名空间的偏移 */
static long long pp_up_sec(void)
{
	struct timespec64 ts;

	ktime_get_boottime_ts64(&ts);
	timens_add_boottime(&ts);
	return ts.tv_sec;
}

/* 每台手机（每次开机）一个固定的数：PID 命名空间编号打散。CPU 时间的比例按它浮动，同一秒开机的几台也不一样 */
static unsigned int pp_seed(void)
{
	struct pid_namespace *ns = task_active_pid_ns(current);
	unsigned int x = ns ? ns->ns.inum : 1;

	x ^= x >> 16;
	x *= 0x7feb352dU;
	x ^= x >> 15;
	x *= 0x846ca68bU;
	x ^= x >> 16;
	return x ? x : 1;
}

/* ---------- kretprobe ---------- */

struct pp_ri {
	struct seq_file *m;
	size_t start;
};

static int pp_entry(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_ri *d = (struct pp_ri *)ri->data;
	struct pid_namespace *ns = task_active_pid_ns(current);
	bool hit;

	if (!ns || ns == &init_pid_ns)
		return 1; /* 宿主机进程：不装返回钩子 */
	read_lock(&slots_lock);
	hit = pp_find(ns) != NULL;
	read_unlock(&slots_lock);
	if (!hit)
		return 1;
	d->m = (struct seq_file *)regs_get_kernel_argument(regs, 0);
	d->start = d->m ? d->m->count : 0;
	return d->m ? 0 : 1;
}

static void pp_done(struct kretprobe_instance *ri, int mode)
{
	struct pp_ri *d = (struct pp_ri *)ri->data;
	struct seq_file *m = d->m;
	struct pp_slot *s;
	char *out;
	int n = -1;

	/* 没输出、或者缓冲区满了（seq_file 会换大缓冲区重来，到时候再改） */
	if (!m || !m->buf || m->count <= d->start || m->count >= m->size)
		return;
	out = this_cpu_ptr(pp_buf); /* 钩子里不会被抢占 */
	read_lock(&slots_lock);
	s = pp_find(task_active_pid_ns(current));
	if (s) {
		int blen = (int)(m->count - d->start);

		if (mode == PP_UPTIME) {
			n = pp_rewrite_uptime(m->buf + d->start, blen, out, PP_LINE_MAX, num_online_cpus(), pp_seed(), pp_up_sec());
		} else if (mode == PP_STAT) {
			/* 开机时长按读的进程所在的时间命名空间算（和 /proc/uptime 一致）。btime 也按它重算：
			 * 魔云腾 Q1 内核的 btime 不跟时间命名空间走（还是宿主机开机时刻，几台一样，踩坑 #134）。 */
			long long up = pp_up_sec();
			long long now = (long long)ktime_get_real_seconds();

			if (up > 0 && now > 1000000000LL)
				n = pp_rewrite_stat(m->buf + d->start, blen, out, PP_LINE_MAX, num_online_cpus(), up, now - up,
						    pp_seed());
		} else {
			n = pp_rewrite(m->buf + d->start, blen, out, PP_LINE_MAX, mode, &s->cfg);
		}
	}
	read_unlock(&slots_lock);
	if (n < 0)
		return;
	if (d->start + n >= m->size) {
		m->count = m->size; /* 放不下：标成溢出，seq_file 换大缓冲区重新输出这一行 */
		return;
	}
	memcpy(m->buf + d->start, out, n);
	m->count = d->start + n;
}

static int pp_ret_mountinfo(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	pp_done(ri, PP_MOUNTINFO);
	return 0;
}

static int pp_ret_mounts(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	pp_done(ri, PP_MOUNTS);
	return 0;
}

static int pp_ret_mountstats(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	pp_done(ri, PP_MOUNTSTATS);
	return 0;
}

/*
 * statfs()/fstatfs()：容器的根目录、/apex 等是 overlay，文件系统类型号是 OVERLAYFS_SUPER_MAGIC，
 * 和改写后挂载表说的 ext4 对不上。本内核里 vfs_statfs 被内联进了系统调用路径，挂它的返回只能抓到对下层
 * ext4 的那次调用（返回的已经是 ext4 类型号），抓不到带 overlay 类型号的那层（踩坑 #80）。真正带 overlay
 * 类型号的是 do_statfs_native / do_statfs64——把内核填好的 kstatfs 拷给用户前的最后一步，所以挂这两个函数的
 * 入口，进去前把 overlay 类型号改成 ext4（只改登记过的手机里的进程）。
 */
#define PP_OVERLAYFS_MAGIC 0x794c7630
#define PP_EXT4_MAGIC 0xEF53
/* overlay（根/系统/vendor 等只读系统分区）本来返回宿主机整块盘的大小（几台手机一样、一眼同一宿主机）。
 * 改成像手机只读系统分区：~6GB、基本占满（留一点点空闲，免得开机时有组件看到「0 空间」出岔）。踩坑 #92。 */
#define PP_SYS_SIZE_BYTES (6ULL << 30)
#define PP_SYS_FILES 300000u

static int pp_statfs_pre(struct kprobe *p, struct pt_regs *regs)
{
	struct kstatfs *st = (struct kstatfs *)regs_get_kernel_argument(regs, 0);
	struct pid_namespace *ns = task_active_pid_ns(current);
	bool hit;

	if (!ns || ns == &init_pid_ns || !st || st->f_type != PP_OVERLAYFS_MAGIC)
		return 0;
	read_lock(&slots_lock);
	hit = pp_find(ns) != NULL;
	read_unlock(&slots_lock);
	if (hit) {
		st->f_type = PP_EXT4_MAGIC;
		if (st->f_bsize >= 512) {
			st->f_blocks = PP_SYS_SIZE_BYTES / st->f_bsize;
			st->f_bfree = st->f_blocks / 64;  /* ~1.5% 空闲，像基本占满的只读系统分区 */
			st->f_bavail = st->f_bfree;
			st->f_files = PP_SYS_FILES;
			st->f_ffree = 0;
		}
	}
	return 0;
}

/* 不同内核这两个符号可能有一个不存在，best-effort 挂：哪个在挂哪个。 */
static struct kprobe statfs_probes[] = {
	{ .symbol_name = "do_statfs_native", .pre_handler = pp_statfs_pre },
	{ .symbol_name = "do_statfs64", .pre_handler = pp_statfs_pre },
};
static bool statfs_ok[ARRAY_SIZE(statfs_probes)];

static struct kretprobe rp_mountinfo = {
	.kp.symbol_name = "show_mountinfo",
	.entry_handler = pp_entry,
	.handler = pp_ret_mountinfo,
	.data_size = sizeof(struct pp_ri),
	.maxactive = 64,
};

static struct kretprobe rp_mounts = {
	.kp.symbol_name = "show_vfsmnt",
	.entry_handler = pp_entry,
	.handler = pp_ret_mounts,
	.data_size = sizeof(struct pp_ri),
	.maxactive = 64,
};

static struct kretprobe rp_mountstats = {
	.kp.symbol_name = "show_vfsstat",
	.entry_handler = pp_entry,
	.handler = pp_ret_mountstats,
	.data_size = sizeof(struct pp_ri),
	.maxactive = 64,
};

static struct kretprobe *probes[] = { &rp_mountinfo, &rp_mounts, &rp_mountstats };

/*
 * /proc/net/tcp、tcp6、udp、udp6（踩坑 #77）：云手机自己的本机端口（蓝牙芯片 6401~6404、基带 9600）和 Docker 的内置 DNS
 * （127.0.0.11）那几行删掉。尽量挂：哪个内核函数不存在就跳过那一个，不影响挂载表那几个。
 */
static int pp_ret_net(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	pp_done(ri, PP_NET);
	return 0;
}

#define PP_NET_PROBE(var, sym) \
	static struct kretprobe var = { .kp.symbol_name = sym, .entry_handler = pp_entry, .handler = pp_ret_net, \
					 .data_size = sizeof(struct pp_ri), .maxactive = 64 }
PP_NET_PROBE(rp_tcp4, "tcp4_seq_show");
PP_NET_PROBE(rp_tcp6, "tcp6_seq_show");
PP_NET_PROBE(rp_udp4, "udp4_seq_show");
PP_NET_PROBE(rp_udp6, "udp6_seq_show");
static struct kretprobe *net_probes[] = { &rp_tcp4, &rp_tcp6, &rp_udp4, &rp_udp6 };
static bool net_ok[ARRAY_SIZE(net_probes)];

/*
 * /proc/bus/input/devices：删掉 QEMU / virtio 等虚拟机输入设备、魔云腾宿主机的 LG 虚拟设备那几块（踩坑 #82、#134）。
 * 另外每台手机的虚拟触摸屏（uinput，名字都是 fts_ts 之类）在宿主机上是同一张列表，开着 8 台每台都能看到 8 个——
 * 记下每个输入设备是在哪个 PID 命名空间里建的（hook input_register_device），手机里读的时候别的手机建的整块删掉，
 * 只留自己的和宿主机真硬件（电源键等）。只比指针、不持引用（命名空间释放后地址被复用也只是多显示一块）。
 */
#define PP_INDEV_MAX 512
struct pp_indev {
	void *dev;
	struct pid_namespace *ns;
};
static struct pp_indev indevs[PP_INDEV_MAX];
static DEFINE_SPINLOCK(indev_lock);

static int pp_indev_reg_pre(struct kprobe *p, struct pt_regs *regs)
{
	void *dev = (void *)regs_get_kernel_argument(regs, 0);
	struct pid_namespace *ns = task_active_pid_ns(current);
	unsigned long flags;
	int i, free = -1;

	if (!dev || !ns || ns == &init_pid_ns)
		return 0;
	spin_lock_irqsave(&indev_lock, flags);
	for (i = 0; i < PP_INDEV_MAX; i++) {
		if (indevs[i].dev == dev) {
			free = i;
			break;
		}
		if (free < 0 && !indevs[i].dev)
			free = i;
	}
	if (free >= 0) {
		indevs[free].dev = dev;
		indevs[free].ns = ns;
	}
	spin_unlock_irqrestore(&indev_lock, flags);
	return 0;
}

static int pp_indev_unreg_pre(struct kprobe *p, struct pt_regs *regs)
{
	void *dev = (void *)regs_get_kernel_argument(regs, 0);
	unsigned long flags;
	int i;

	spin_lock_irqsave(&indev_lock, flags);
	for (i = 0; i < PP_INDEV_MAX; i++)
		if (indevs[i].dev == dev) {
			indevs[i].dev = NULL;
			indevs[i].ns = NULL;
		}
	spin_unlock_irqrestore(&indev_lock, flags);
	return 0;
}

static struct kprobe kp_indev_reg = { .symbol_name = "input_register_device", .pre_handler = pp_indev_reg_pre };
static struct kprobe kp_indev_unreg = { .symbol_name = "input_unregister_device", .pre_handler = pp_indev_unreg_pre };
static struct kprobe *indev_probes[] = { &kp_indev_reg, &kp_indev_unreg };
static bool indev_ok;

/* 这个输入设备是别的命名空间（别的手机）建的吗 */
static bool pp_indev_foreign(void *dev, struct pid_namespace *me)
{
	unsigned long flags;
	bool foreign = false;
	int i;

	spin_lock_irqsave(&indev_lock, flags);
	for (i = 0; i < PP_INDEV_MAX; i++)
		if (indevs[i].dev == dev) {
			foreign = indevs[i].ns != me;
			break;
		}
	spin_unlock_irqrestore(&indev_lock, flags);
	return foreign;
}

struct pp_input_ri {
	struct pp_ri base;
	void *dev;
};

static int pp_input_entry(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_input_ri *d = (struct pp_input_ri *)ri->data;
	void *v = (void *)regs_get_kernel_argument(regs, 1);

	if (pp_entry(ri, regs))
		return 1;
	/* input_devices_seq_show(seq, v)：v 是 input_dev_list 上的 dev->node */
	d->dev = v ? (void *)container_of((struct list_head *)v, struct input_dev, node) : NULL;
	return 0;
}

static int pp_ret_input(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_input_ri *d = (struct pp_input_ri *)ri->data;
	struct seq_file *m = d->base.m;

	if (indev_ok && d->dev && m && m->buf && m->count > d->base.start && m->count < m->size &&
	    pp_indev_foreign(d->dev, task_active_pid_ns(current))) {
		m->count = d->base.start; /* 别的手机的设备：整块删掉 */
		return 0;
	}
	pp_done(ri, PP_INPUT);
	return 0;
}
static struct kretprobe rp_input = {
	.kp.symbol_name = "input_devices_seq_show",
	.entry_handler = pp_input_entry,
	.handler = pp_ret_input,
	.data_size = sizeof(struct pp_input_ri),
	.maxactive = 64,
};
static bool input_ok;

/*
 * 手机里的无线网卡名（踩坑 #76 / #134）：真机是 phy0，我们的是 pps<手机ID>（管家建网卡时起的，用来找它）。
 * 管家把网卡搬进手机的网络命名空间后改名 phy0，但内核 cfg80211_dev_check_name 有两条限制：名字全内核唯一、
 * 「phyN」只许 N 等于它自己的编号（编号全局递增，开过几十台以后早就不是 0 了）——所以一直改不成。
 * 每台手机的网络命名空间里只有自己这一块网卡，/sys/class/ieee80211 也按网络命名空间分开，重名没有冲突。
 * 这里只对「不在宿主机网络命名空间里的进程」把改成 phy<数字> 的 -EINVAL 放行；宿主机里照旧。
 * 关机前管家会把名字改回 pps…（网卡回到宿主机时不和别的 phy0 撞名）。
 */
struct pp_phy_ri {
	bool hit;
};

static bool pp_is_phyn(const char *s)
{
	int i;

	if (!s || s[0] != 'p' || s[1] != 'h' || s[2] != 'y' || !s[3])
		return false;
	for (i = 3; s[i]; i++)
		if (s[i] < '0' || s[i] > '9' || i > 6)
			return false;
	return true;
}

static int pp_phy_entry(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_phy_ri *d = (struct pp_phy_ri *)ri->data;
	const char *name = (const char *)regs_get_kernel_argument(regs, 1);
	struct nsproxy *nsp = current->nsproxy;

	if (!nsp || !nsp->net_ns || nsp->net_ns == &init_net || !pp_is_phyn(name))
		return 1;
	d->hit = true;
	return 0;
}

static int pp_phy_ret(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_phy_ri *d = (struct pp_phy_ri *)ri->data;

	/* 返回值是 int：只看 w0（x0 高 32 位不保证是符号扩展） */
	if (d->hit && (int)regs_return_value(regs) == -EINVAL)
		regs_set_return_value(regs, 0);
	return 0;
}

static struct kretprobe rp_phy = {
	.kp.symbol_name = "cfg80211_dev_check_name",
	.entry_handler = pp_phy_entry,
	.handler = pp_phy_ret,
	.data_size = sizeof(struct pp_phy_ri),
	.maxactive = 8,
};
static bool phy_ok;

/* /proc/uptime（踩坑 #90）：空闲时间（第二个数）本来是宿主机累计的，几台一样、远大于本机开机时长，一看就不对。
 * 改成 ≈ 本机开机时长 × 在线 CPU 数 × 0.98（像刚开机不久、基本空闲的真机）。 */
static int pp_ret_uptime(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	pp_done(ri, PP_UPTIME);
	return 0;
}
static struct kretprobe rp_uptime = {
	.kp.symbol_name = "uptime_proc_show",
	.entry_handler = pp_entry,
	.handler = pp_ret_uptime,
	.data_size = sizeof(struct pp_ri),
	.maxactive = 16,
};
static bool uptime_ok;

/* /proc/stat（踩坑 #94）：cpu / cpuN 行是宿主机累计时间，几台一样、和本机开机时长不符（母机级相关性）。
 * 按本机开机时长重算（btime 从输出里读、ktime_get_real_seconds 算 now）。 */
static int pp_ret_stat(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	pp_done(ri, PP_STAT);
	return 0;
}
static struct kretprobe rp_stat = {
	.kp.symbol_name = "show_stat",
	.entry_handler = pp_entry,
	.handler = pp_ret_stat,
	.data_size = sizeof(struct pp_ri),
	.maxactive = 16,
};
static bool stat_ok;

/*
 * /proc/modules（踩坑 #91）：App（uid≥10000）能读到宿主机和我们自己的内核模块（pp_mnt / pp_uts…）一看就露馅。
 * 真机 SELinux 不让 App 读 proc_modules，open 直接 -EACCES。这里对「登记过的手机里、uid≥10000 的 App」把
 * modules_open 的成功返回改成 -EACCES；为避免泄漏，先 seq_release 掉 seq_open 已分配的 seq_file。
 * root / system（uid<10000）照常能读（真机上特权域也能读，保持一致）。modules_open 这个符号是唯一的（m_show 不是）。
 */
struct pp_open_ri {
	struct inode *inode;
	struct file *file;
};

static bool pp_app_in_phone(void)
{
	struct pid_namespace *ns = task_active_pid_ns(current);
	bool hit;

	if (!ns || ns == &init_pid_ns)
		return false;
	if (from_kuid(&init_user_ns, current_uid()) < 10000)
		return false;
	read_lock(&slots_lock);
	hit = pp_find(ns) != NULL;
	read_unlock(&slots_lock);
	return hit;
}

static int pp_modules_entry(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_open_ri *d = (struct pp_open_ri *)ri->data;

	if (!pp_app_in_phone())
		return 1; /* 不是手机里的 App：不装返回钩子，照常 */
	d->inode = (struct inode *)regs_get_kernel_argument(regs, 0);
	d->file = (struct file *)regs_get_kernel_argument(regs, 1);
	return 0;
}

static int pp_modules_ret(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_open_ri *d = (struct pp_open_ri *)ri->data;

	if ((int)regs_return_value(regs) == 0 && d->file) {
		seq_release(d->inode, d->file); /* 释放 seq_open 分配的 seq_file，避免泄漏 */
		d->file->private_data = NULL;   /* 失败的 open 不会再调 release，置空多一层保险 */
		regs_set_return_value(regs, (unsigned long)(-EACCES));
	}
	return 0;
}

static struct kretprobe rp_modules = {
	.kp.symbol_name = "modules_open",
	.entry_handler = pp_modules_entry,
	.handler = pp_modules_ret,
	.data_size = sizeof(struct pp_open_ri),
	.maxactive = 16,
};
static bool modules_ok;

/*
 * /proc/<pid>/maps、/proc/<pid>/smaps（踩坑 #241）：显卡 / Vulkan 转接库（disguise.go）dlopen 的真驱动挂在
 * 隐藏点名上——/vendor/lib64/egl/.glreal.so、/vendor/lib64/hw/.vkreal.so。这两个点名文件会出现在几乎每个 App
 * 的内存映射里（App 读自己的 /proc/self/maps 零权限就能看到），真机没有、一眼是改过的。学魔云腾内核 hidemap
 * 的效果：对登记过的手机，把输出里含这两个名字的那一条（maps 一行 / smaps 一整块）删掉。shim 自己的正常名
 * （libGLES_<名>.so、vulkan.<hal>.so）保留——真机本来就看得到自己的 GPU 驱动，留着才像。
 * 名字是我们自己定的固定隐藏名（disguise.go），所以写死在这里，不用每台手机单独配。
 */
static const char *const pp_hidden_maps[] = {
	"/.glreal.so",
	"/.vkreal.so",
};

static bool pp_block_hidden(const char *s, int len)
{
	int i, j;

	for (i = 0; i < (int)ARRAY_SIZE(pp_hidden_maps); i++) {
		const char *h = pp_hidden_maps[i];
		int hn = (int)strlen(h);

		for (j = 0; j + hn <= len; j++)
			if (memcmp(s + j, h, hn) == 0)
				return true;
	}
	return false;
}

/* show_map(m,v)/show_smap(m,v)：arg0 是 seq_file（pp_entry already 记下起点）。返回时这一条里含隐藏驱动名就整条删掉。 */
static int pp_ret_maps(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct pp_ri *d = (struct pp_ri *)ri->data;
	struct seq_file *m = d->m;

	if (!m || !m->buf || m->count <= d->start || m->count >= m->size)
		return 0; /* 没输出 / 缓冲区满了换大的重来（到时候再删） */
	if (pp_block_hidden(m->buf + d->start, (int)(m->count - d->start)))
		m->count = d->start; /* 含 .glreal.so / .vkreal.so：整条删掉 */
	return 0;
}
static struct kretprobe rp_maps = {
	.kp.symbol_name = "show_map",
	.entry_handler = pp_entry,
	.handler = pp_ret_maps,
	.data_size = sizeof(struct pp_ri),
	.maxactive = 64,
};
static struct kretprobe rp_smaps = {
	.kp.symbol_name = "show_smap",
	.entry_handler = pp_entry,
	.handler = pp_ret_maps,
	.data_size = sizeof(struct pp_ri),
	.maxactive = 64,
};
static bool maps_ok, smaps_ok;

/*
 * 宿主机的「紧急按钮」/proc/sysrq-trigger（踩坑 #136）：手机容器是特权的，安卓重启时卸载分区卸不干净会往里写 u
 * （宿主机所有文件系统紧急改只读）——实测一台手机 vold 失败触发重启，整块板子瘫了。容器里在 /proc/sysrq-trigger 上
 * 挂 /dev/null 挡不住：安卓开机会在 /proc 上再挂一层新的 proc。所以在内核里挡：不在宿主机 PID 命名空间里的进程
 * （所有容器）写它，把用户缓冲区指针换成 0，内核读不到字符直接返回 -EFAULT，什么都不做。
 */
static int pp_sysrq_pre(struct kprobe *p, struct pt_regs *regs)
{
	struct pid_namespace *ns = task_active_pid_ns(current);

	if (!ns || ns == &init_pid_ns)
		return 0;
#ifdef CONFIG_ARM64
	regs->regs[1] = 0; /* write_sysrq_trigger(file, buf, count, ppos)：buf */
#elif defined(CONFIG_X86_64)
	regs->si = 0;
#endif
	pr_notice_ratelimited("pp_mnt: 挡住了容器里写 /proc/sysrq-trigger（pid %d %s）\n", task_pid_nr(current), current->comm);
	return 0;
}
static struct kprobe kp_sysrq = { .symbol_name = "write_sysrq_trigger", .pre_handler = pp_sysrq_pre };
static bool sysrq_ok;

/*
 * 安卓关机 / 重启时对 /data 发 F2FS_IOC_SHUTDOWN（踩坑 #135）：号和 EXT4_IOC_SHUTDOWN 一样（_IOR('X', 125, __u32)），
 * 先刷盘再把整个文件系统停掉、之后一直 I/O 错误。手机的 /data 是宿主机的盘（磁盘镜像或宿主机目录 bind）——
 * 目录 bind 的话停掉的是宿主机整块盘。容器里发的一律改成无效命令号（返回 -ENOTTY，安卓记一行日志照常关机）。
 */
#define PP_IOC_SHUTDOWN 0x8004587dU
static int pp_fsdown_pre(struct kprobe *p, struct pt_regs *regs)
{
	struct pid_namespace *ns = task_active_pid_ns(current);

	if (!ns || ns == &init_pid_ns)
		return 0;
#ifdef CONFIG_ARM64
	if ((unsigned int)regs->regs[1] != PP_IOC_SHUTDOWN) /* ext4_ioctl(file, cmd, arg)：cmd */
		return 0;
	regs->regs[1] = 0;
#elif defined(CONFIG_X86_64)
	if ((unsigned int)regs->si != PP_IOC_SHUTDOWN)
		return 0;
	regs->si = 0;
#endif
	pr_notice_ratelimited("pp_mnt: 挡住了容器里停用文件系统（pid %d %s）\n", task_pid_nr(current), current->comm);
	return 0;
}
/*
 * WiFi 扫描结果的时间（踩坑 #135）：nl80211 给每个热点带 NL80211_BSS_LAST_SEEN_BOOTTIME（宿主机的开机时间），
 * wpa_supplicant 用自己的 CLOCK_BOOTTIME 减它算「多久以前扫到的」。手机在时间命名空间里、开机时长改过，
 * 两边差了偏移量（几十天）→ 热点被当成很久以前扫到的，「scan result not recent enough」一直不连。
 * 在 nl80211_dump_scan 期间（记下是哪个进程），把它往外写的这个属性加上该进程时间命名空间的开机时间偏移。
 * nl80211_send_bss 被内联了，所以挂 nla_put_64bit：nla_put_u64_64bit 传的是调用方栈上的临时变量，原地改不影响别人。
 */
#define PP_SCAN_SLOTS 32
static struct task_struct *pp_scan_task[PP_SCAN_SLOTS];
static atomic_t pp_scan_n = ATOMIC_INIT(0);
static DEFINE_SPINLOCK(pp_scan_lock);

static int pp_scan_entry(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	struct nsproxy *nsp = current->nsproxy;
	int i;

	*(int *)ri->data = -1;
	if (!nsp || !nsp->time_ns || (!nsp->time_ns->offsets.boottime.tv_sec && !nsp->time_ns->offsets.boottime.tv_nsec))
		return 1;
	spin_lock(&pp_scan_lock);
	for (i = 0; i < PP_SCAN_SLOTS; i++)
		if (!pp_scan_task[i]) {
			pp_scan_task[i] = current;
			*(int *)ri->data = i;
			atomic_inc(&pp_scan_n);
			break;
		}
	spin_unlock(&pp_scan_lock);
	return *(int *)ri->data < 0;
}

static int pp_scan_ret(struct kretprobe_instance *ri, struct pt_regs *regs)
{
	int i = *(int *)ri->data;

	if (i >= 0) {
		spin_lock(&pp_scan_lock);
		pp_scan_task[i] = NULL;
		atomic_dec(&pp_scan_n);
		spin_unlock(&pp_scan_lock);
	}
	return 0;
}

static struct kretprobe rp_scan = {
	.kp.symbol_name = "nl80211_dump_scan",
	.entry_handler = pp_scan_entry,
	.handler = pp_scan_ret,
	.data_size = sizeof(int),
	.maxactive = 32,
};
static bool scan_ok;

static int pp_nla64_pre(struct kprobe *p, struct pt_regs *regs)
{
	struct timespec64 ts;
	u64 *v;
	int i;
	bool mine = false;

	if (!atomic_read(&pp_scan_n))
		return 0;
	/* nla_put_64bit(skb, attrtype, attrlen, data, padattr) */
	if ((int)regs_get_kernel_argument(regs, 1) != NL80211_BSS_LAST_SEEN_BOOTTIME ||
	    (int)regs_get_kernel_argument(regs, 2) != sizeof(u64))
		return 0;
	for (i = 0; i < PP_SCAN_SLOTS; i++)
		if (READ_ONCE(pp_scan_task[i]) == current)
			mine = true;
	if (!mine)
		return 0;
	v = (u64 *)regs_get_kernel_argument(regs, 3);
	ts = ns_to_timespec64(*v);
	timens_add_boottime(&ts);
	*v = timespec64_to_ns(&ts);
	return 0;
}
static struct kprobe kp_nla64 = { .symbol_name = "nla_put_64bit", .pre_handler = pp_nla64_pre };
static bool nla64_ok;

static struct kprobe kp_ext4down = { .symbol_name = "ext4_ioctl", .pre_handler = pp_fsdown_pre };
static struct kprobe kp_f2fsdown = { .symbol_name = "f2fs_ioctl", .pre_handler = pp_fsdown_pre };
static bool ext4down_ok, f2fsdown_ok;

/* ---------- /proc/pp_mnt ---------- */

static struct pid_namespace *pp_ns_of(long nr)
{
	struct pid *pid = find_get_pid((pid_t)nr);
	struct task_struct *task;
	struct pid_namespace *ns = NULL;

	if (!pid)
		return NULL;
	task = get_pid_task(pid, PIDTYPE_PID);
	put_pid(pid);
	if (!task)
		return NULL;
	ns = task_active_pid_ns(task);
	if (ns)
		ns = get_pid_ns(ns);
	put_task_struct(task);
	return ns;
}

static ssize_t pp_mnt_write(struct file *file, const char __user *ubuf, size_t len, loff_t *off)
{
	char buf[PP_PREFIX_MAX + PP_SRC_MAX + 32];
	char *p, *cmd, *spid, *prefix, *src;
	struct pid_namespace *ns, *drop[PP_DROP_MAX + 2];
	struct pp_slot *s;
	long nr;
	int i, ndrop = 0, ret = 0;

	if (!capable(CAP_SYS_ADMIN))
		return -EPERM;
	if (len == 0 || len >= sizeof(buf))
		return -EINVAL;
	if (copy_from_user(buf, ubuf, len))
		return -EFAULT;
	buf[len] = '\0';
	p = strim(buf);
	cmd = strsep(&p, " ");
	if (!cmd || !p)
		return -EINVAL;
	spid = strsep(&p, "|");
	if (!spid || kstrtol(spid, 10, &nr) || nr <= 1)
		return -EINVAL;
	ns = pp_ns_of(nr);
	if (!ns)
		return -ESRCH;
	if (ns == &init_pid_ns) {
		put_pid_ns(ns);
		return -EPERM; /* 不改宿主机自己的 */
	}

	write_lock(&slots_lock);
	if (strcmp(cmd, "add") == 0) {
		prefix = strsep(&p, "|");
		src = p;
		if (!prefix || !src || strlen(prefix) >= PP_PREFIX_MAX || strlen(src) >= PP_SRC_MAX || prefix[0] != '/') {
			ret = -EINVAL;
			goto out;
		}
		/* 顺手清掉已经关了的手机 */
		for (i = 0; i < PP_SLOTS && ndrop < PP_DROP_MAX; i++)
			if (slots[i].ns && slots[i].ns != ns && pp_ns_dead(slots[i].ns)) {
				drop[ndrop++] = slots[i].ns;
				slots[i].ns = NULL;
			}
		s = pp_find(ns);
		if (s) {
			drop[ndrop++] = ns; /* 已经有一份引用了 */
		} else {
			for (i = 0; i < PP_SLOTS && slots[i].ns; i++)
				;
			if (i == PP_SLOTS) {
				ret = -ENOSPC;
				drop[ndrop++] = ns;
				goto out;
			}
			s = &slots[i];
			s->ns = ns;
		}
		strscpy(s->cfg.prefix, prefix, sizeof(s->cfg.prefix));
		strscpy(s->cfg.src, src, sizeof(s->cfg.src));
	} else if (strcmp(cmd, "del") == 0) {
		s = pp_find(ns);
		if (s) {
			drop[ndrop++] = s->ns;
			s->ns = NULL;
		}
		drop[ndrop++] = ns;
	} else {
		ret = -EINVAL;
		drop[ndrop++] = ns;
	}
out:
	write_unlock(&slots_lock);
	for (i = 0; i < ndrop; i++)
		put_pid_ns(drop[i]);
	return ret ? ret : (ssize_t)len;
}

static int pp_mnt_show(struct seq_file *m, void *v)
{
	int i, n = 0;

	read_lock(&slots_lock);
	for (i = 0; i < PP_SLOTS; i++)
		if (slots[i].ns && !pp_ns_dead(slots[i].ns))
			n++;
	read_unlock(&slots_lock);
	seq_printf(m, "phones %d\n", n);
	return 0;
}

static int pp_mnt_open(struct inode *inode, struct file *file)
{
	return single_open(file, pp_mnt_show, NULL);
}

static const struct proc_ops pp_mnt_ops = {
	.proc_open = pp_mnt_open,
	.proc_read = seq_read,
	.proc_lseek = seq_lseek,
	.proc_release = single_release,
	.proc_write = pp_mnt_write,
};

static struct proc_dir_entry *entry;

static int __init pp_mnt_init(void)
{
	int ret;

	/* 全挂上或全不挂 */
	ret = register_kretprobes(probes, ARRAY_SIZE(probes));
	if (ret) {
		pr_err("pp_mnt: 挂内核函数失败 %d（show_mountinfo / show_vfsmnt / show_vfsstat）\n", ret);
		return ret;
	}
	entry = proc_create("pp_mnt", 0600, NULL, &pp_mnt_ops);
	if (!entry) {
		unregister_kretprobes(probes, ARRAY_SIZE(probes));
		return -ENOMEM;
	}
	{
		int i;

		for (i = 0; i < ARRAY_SIZE(net_probes); i++) {
			net_ok[i] = register_kretprobe(net_probes[i]) == 0;
			if (!net_ok[i])
				pr_info("pp_mnt: 没挂上 %s（这个连接表照旧）\n", net_probes[i]->kp.symbol_name);
		}
		for (i = 0; i < ARRAY_SIZE(statfs_probes); i++) {
			statfs_ok[i] = register_kprobe(&statfs_probes[i]) == 0;
			if (!statfs_ok[i])
				pr_info("pp_mnt: 没挂上 %s（statfs 类型号照旧）\n", statfs_probes[i].symbol_name);
		}
		sysrq_ok = register_kprobe(&kp_sysrq) == 0;
		if (!sysrq_ok)
			pr_warn("pp_mnt: 没挂上 write_sysrq_trigger（容器里的安卓还能按宿主机的紧急按钮！）\n");
		ext4down_ok = register_kprobe(&kp_ext4down) == 0;
		if (!ext4down_ok)
			pr_warn("pp_mnt: 没挂上 ext4_ioctl（容器里的安卓关机时还能停用宿主机的盘！）\n");
		f2fsdown_ok = register_kprobe(&kp_f2fsdown) == 0;
		nla64_ok = register_kprobe(&kp_nla64) == 0;
		scan_ok = nla64_ok && register_kretprobe(&rp_scan) == 0;
		if (!scan_ok)
			pr_info("pp_mnt: 没挂上 nl80211_dump_scan / nla_put_64bit（手机里 WiFi 扫描结果时间照旧，可能连不上）\n");
		indev_ok = register_kprobes(indev_probes, ARRAY_SIZE(indev_probes)) == 0;
		if (!indev_ok)
			pr_info("pp_mnt: 没挂上 input_register_device（别的手机的输入设备照样看得到）\n");
		phy_ok = register_kretprobe(&rp_phy) == 0;
		if (!phy_ok)
			pr_info("pp_mnt: 没挂上 cfg80211_dev_check_name（手机里网卡名改不成 phy0）\n");
		input_ok = register_kretprobe(&rp_input) == 0;
		if (!input_ok)
			pr_info("pp_mnt: 没挂上 input_devices_seq_show（/proc/bus/input/devices 照旧）\n");
		uptime_ok = register_kretprobe(&rp_uptime) == 0;
		if (!uptime_ok)
			pr_info("pp_mnt: 没挂上 uptime_proc_show（/proc/uptime 空闲时间照旧）\n");
		stat_ok = register_kretprobe(&rp_stat) == 0;
		if (!stat_ok)
			pr_info("pp_mnt: 没挂上 show_stat（/proc/stat CPU 时间照旧）\n");
		modules_ok = register_kretprobe(&rp_modules) == 0;
		if (!modules_ok)
			pr_info("pp_mnt: 没挂上 modules_open（/proc/modules 对 App 照旧）\n");
		maps_ok = register_kretprobe(&rp_maps) == 0;
		if (!maps_ok)
			pr_info("pp_mnt: 没挂上 show_map（/proc/pid/maps 里的 .glreal.so/.vkreal.so 照旧露）\n");
		smaps_ok = register_kretprobe(&rp_smaps) == 0;
		if (!smaps_ok)
			pr_info("pp_mnt: 没挂上 show_smap（/proc/pid/smaps 里的隐藏驱动名照旧露）\n");
	}
	return 0;
}

static void __exit pp_mnt_exit(void)
{
	int i;

	proc_remove(entry);
	if (smaps_ok)
		unregister_kretprobe(&rp_smaps);
	if (maps_ok)
		unregister_kretprobe(&rp_maps);
	if (modules_ok)
		unregister_kretprobe(&rp_modules);
	if (stat_ok)
		unregister_kretprobe(&rp_stat);
	if (uptime_ok)
		unregister_kretprobe(&rp_uptime);
	if (input_ok)
		unregister_kretprobe(&rp_input);
	if (phy_ok)
		unregister_kretprobe(&rp_phy);
	if (sysrq_ok)
		unregister_kprobe(&kp_sysrq);
	if (ext4down_ok)
		unregister_kprobe(&kp_ext4down);
	if (scan_ok)
		unregister_kretprobe(&rp_scan);
	if (nla64_ok)
		unregister_kprobe(&kp_nla64);
	if (f2fsdown_ok)
		unregister_kprobe(&kp_f2fsdown);
	if (indev_ok)
		unregister_kprobes(indev_probes, ARRAY_SIZE(indev_probes));
	for (i = 0; i < ARRAY_SIZE(statfs_probes); i++)
		if (statfs_ok[i])
			unregister_kprobe(&statfs_probes[i]);
	for (i = 0; i < ARRAY_SIZE(net_probes); i++)
		if (net_ok[i])
			unregister_kretprobe(net_probes[i]);
	unregister_kretprobes(probes, ARRAY_SIZE(probes));
	for (i = 0; i < PP_SLOTS; i++)
		if (slots[i].ns) {
			put_pid_ns(slots[i].ns);
			slots[i].ns = NULL;
		}
}

module_init(pp_mnt_init);
module_exit(pp_mnt_exit);
MODULE_LICENSE("GPL");
MODULE_DESCRIPTION("prism-phone: hide container traces in per-phone mount tables");
