#!/bin/sh
# 每 15 分钟记一次当前时间，给下次开机用（踩坑 #280）。
# Q1 没有时钟芯片（无 /dev/rtc），开机由 OpenRC 的 swclock 把系统时间设成下面这个文件的修改时间，
# 但这个文件只在正常关机时更新；直接断电的话一直停在旧日子，开机后要等联网对时才准。
# 装到 /etc/periodic/15min/pp-save-clock（板子 crond 开机自启，每 15 分钟跑一次；名字里不能有点，run-parts 会跳过）。
f=/var/lib/misc/openrc-shutdowntime
[ -e "$f" ] || exit 0
# 只往前记：现在的时间比记录还旧（时间不对）就不动。
[ "$(date +%s)" -gt "$(stat -c %Y "$f")" ] || exit 0
touch "$f"
