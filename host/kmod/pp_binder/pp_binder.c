// pp_binder：运行时多建 binder 设备（binder37、binder38…），突破魔云腾 Q1 内核写死的 36 个（12 台多开上限）。
// 原理：复刻内核 init_binder_device()——kzalloc 一个 binder_device（内嵌 miscdevice），misc_register 它。
// 安卓打开 /dev/binderN 时 binder_open 用 container_of(filp->private_data, binder_device, miscdev) 找到这台的
// context，所以这些设备和内核自带的 binder1..36 完全等价。binder_fops 是内核全局符号，地址从 /proc/kallsyms 传进来。
// 不碰内核的 static binder_devices 链表（设备靠 container_of 工作、不靠链表枚举），自己记一份做卸载清理，更安全。
// 结构体照内核源码树 drivers/android/binder_internal.h 原样抄，编译时用板子内核头文件、布局和内核一致。
// 加载：fops_addr=0x$(grep -w binder_fops /proc/kallsyms|awk '{print $1}') start=37 count=<多建几个>（管家
// binderSlotCount() 读 /dev/binderN 数量 ÷3 自动用上）。踩坑 #178。
#include <linux/module.h>
#include <linux/miscdevice.h>
#include <linux/mutex.h>
#include <linux/refcount.h>
#include <linux/uidgid.h>
#include <linux/slab.h>
#include <linux/fs.h>

struct binder_node;
struct binder_context {
	struct binder_node *binder_context_mgr_node;
	struct mutex context_mgr_node_lock;
	kuid_t binder_context_mgr_uid;
	const char *name;
};
struct binder_device {
	struct hlist_node hlist;
	struct miscdevice miscdev;
	struct binder_context context;
	struct inode *binderfs_inode;
	refcount_t ref;
};

static unsigned long fops_addr;
module_param(fops_addr, ulong, 0444);
MODULE_PARM_DESC(fops_addr, "kernel binder_fops address (from /proc/kallsyms)");
static int start = 37;
module_param(start, int, 0444);
static int count = 3;
module_param(count, int, 0444);

#define PPB_MAX 400
static struct binder_device *devs[PPB_MAX];
static char names[PPB_MAX][16];
static int ndevs;

static int ppb_add(int num)
{
	struct binder_device *bd;
	int ret;

	bd = kzalloc(sizeof(*bd), GFP_KERNEL);
	if (!bd)
		return -ENOMEM;
	snprintf(names[ndevs], sizeof(names[ndevs]), "binder%d", num);
	bd->miscdev.fops = (const struct file_operations *)fops_addr;
	bd->miscdev.minor = MISC_DYNAMIC_MINOR;
	bd->miscdev.name = names[ndevs];
	bd->miscdev.mode = 0666; // 和内核自带的 binder1..36 一样 666：不设默认 0600，安卓 servicemanager（非 root）打不开会崩（踩坑 #178）
	refcount_set(&bd->ref, 1);
	bd->context.binder_context_mgr_uid = INVALID_UID;
	bd->context.name = names[ndevs];
	mutex_init(&bd->context.context_mgr_node_lock);
	ret = misc_register(&bd->miscdev);
	if (ret < 0) {
		kfree(bd);
		return ret;
	}
	devs[ndevs++] = bd;
	return 0;
}

static int __init ppb_init(void)
{
	int i;

	if (!fops_addr) {
		pr_err("pp_binder: need fops_addr=<binder_fops address>\n");
		return -EINVAL;
	}
	for (i = 0; i < count && ndevs < PPB_MAX; i++) {
		int ret = ppb_add(start + i);

		if (ret) {
			pr_err("pp_binder: create binder%d failed %d\n", start + i, ret);
			break;
		}
	}
	pr_info("pp_binder: created %d binder devices (from binder%d)\n", ndevs, start);
	return 0;
}

static void __exit ppb_exit(void)
{
	int i;

	for (i = 0; i < ndevs; i++) {
		misc_deregister(&devs[i]->miscdev);
		kfree(devs[i]);
	}
	pr_info("pp_binder: removed %d binder devices\n", ndevs);
}

module_init(ppb_init);
module_exit(ppb_exit);
MODULE_LICENSE("GPL");
MODULE_DESCRIPTION("extra binder devices for multi-instance (prism-phone)");
