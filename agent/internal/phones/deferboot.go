package phones

import "context"

// deferredBootComponents 镜像里用 sysconfig component-override「默认关」的部件（host/image/add-defer-boot.sh）：
// 它们能在解锁前被系统拉起，但所属 App 首次运行会在解锁前读加密数据崩一次（踩坑 #264）。
// 开机完成（已解锁）后在这里打开，之后状态存在 /data 里一直开着。没装这个 App（不带商店的镜像）pm 报错，忽略。
var deferredBootComponents = []string{
	"com.google.android.apps.wellbeing/.common.receiver.coalescedreceivers.LockedBootCompletedCoalescedBroadcast_Receiver",
	"com.google.android.apps.wellbeing/.azr.impl.AzrConditionProviderService", // A16 版的勿扰条件服务
	"com.google.android.apps.wellbeing/.dnd.impl.DndConditionProviderService", // A15 版的（同一个东西，名字不同）
}

// enableDeferredComponents 开机完成后把镜像里「默认关」的部件打开（每次开机都做，已打开的 pm 不改什么）。
func (s *Service) enableDeferredComponents(ctx context.Context, id string) {
	for _, c := range deferredBootComponents {
		_, _ = s.run.Run(ctx, "docker", "exec", containerName(id), "pm", "enable", c)
	}
}
