// SPDX-License-Identifier: GPL-2.0
/*
 * pp_evtime：手机读触摸事件时，把事件时间换成手机自己的时钟（踩坑 #209）。
 *
 * 每台手机活在自己的时间命名空间里（开机时长是假的，#49/#50），手机的 CLOCK_MONOTONIC 比宿主机快几天。
 * 但内核给输入事件盖的时间戳永远是宿主机的单调时钟（evdev 不认时间命名空间）。小助手经 uinput 注入的
 * 触摸到了安卓那里就成了「几天前的事件」：安卓 14 / 16 的 InputDispatcher 超过 10 秒就当过期丢掉
 * （日志 "Dropped event because it is stale"），右键长按 / 实时拖拽没反应；安卓 15 会自己改成当前时间所以正常。
 *
 * 做法：kprobe 挂 input_event_to_user（evdev_read 把事件拷给用户态时调用，在读者自己的上下文里），
 * 读者在非初始时间命名空间时，把事件时间加上它的 monotonic 偏移。evdev_read 传进来的是栈上的副本，改它不影响别人。
 * 宿主机自己的进程（偏移为 0）完全不变。
 * 已知局限：读者如果把 evdev 时钟设成 REALTIME（安卓不这么用）也会被加偏移。
 */
#include <linux/module.h>
#include <linux/kprobes.h>
#include <linux/input.h>
#include <linux/nsproxy.h>
#include <linux/sched.h>
#include <linux/time_namespace.h>

static unsigned long adjusted;
module_param(adjusted, ulong, 0444);
MODULE_PARM_DESC(adjusted, "已改过时间的事件数（验证用）");

static int pp_pre(struct kprobe *p, struct pt_regs *regs)
{
	struct input_event *ev = (struct input_event *)regs->regs[1];
	struct time_namespace *ns;
	struct timespec64 off;
	long usec;

	if (!ev || !current->nsproxy)
		return 0;
	ns = current->nsproxy->time_ns;
	if (!ns)
		return 0;
	off = ns->offsets.monotonic;
	if (!off.tv_sec && !off.tv_nsec)
		return 0;
	ev->input_event_sec += off.tv_sec;
	usec = (long)ev->input_event_usec + off.tv_nsec / 1000;
	if (usec >= USEC_PER_SEC) {
		usec -= USEC_PER_SEC;
		ev->input_event_sec++;
	}
	ev->input_event_usec = usec;
	adjusted++;
	return 0;
}

static struct kprobe kp = {
	.symbol_name = "input_event_to_user",
	.pre_handler = pp_pre,
};

static int __init pp_init(void)
{
	int ret = register_kprobe(&kp);

	if (ret)
		pr_err("pp_evtime: register_kprobe input_event_to_user: %d\n", ret);
	else
		pr_info("pp_evtime: loaded\n");
	return ret;
}

static void __exit pp_exit(void)
{
	unregister_kprobe(&kp);
	pr_info("pp_evtime: unloaded (%lu events adjusted)\n", adjusted);
}

module_init(pp_init);
module_exit(pp_exit);
MODULE_LICENSE("GPL");
MODULE_DESCRIPTION("prism-phone: input event timestamps in the reader's time namespace");
