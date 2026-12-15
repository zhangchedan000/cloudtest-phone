# 云手机音频配置

管家在每次创建容器时，为带有 `prism.audio=1` 标签的镜像生成独立的主音频策略、参数文件，并只读挂载 32 位和 64 位 HAL。机型库更新后在下次完整开机时生效。待机恢复沿用原音频服务。旧镜像没有该标签时沿用镜像自己的实现。

机型 JSON 的顶层可以包含以下可选字段。完整机型包里的 `audio.json` 直接使用下例中 `audio` 对应的对象。

```json
{
  "audio": {
    "driverName": "Lab Audio 2",
    "author": "Audio Lab",
    "earpiece": true,
    "wiredHeadset": false,
    "bluetoothSco": true,
    "microphones": [
      {"description":"Mic 1","address":"bottom","location":1,"directionality":1,"minSpl":28.5,"maxSpl":132.5},
      {"description":"Mic 2","address":"back","location":1,"directionality":3}
    ]
  }
}
```

- 导入时先解析采集到的主音频策略和声卡 0 的描述，再按字段应用 `device_info.json` 的 `audio`、包内 `audio.json`。机型档 JSON 也可从 `values.audio` 导入。魔云腾 `mirInfo` 仅导入 type 15 内置麦克风。外设连接状态和端口 ID 由当前 Android 分配。
- 优先使用导入的 `driverName`。缺少名称时用“机型 / 芯片”命名，例如 `Xiaomi Civi 3 / MT6896`。只有一项时使用该项，两项都没有时使用 `Primary Audio`。未指定 author 时使用 Prism Phone / AOSP。名称属于虚拟 HAL 模块信息，可在模块 dump 中核验。程序文件名仍是 Android 加载器使用的 audio.primary.default.so。Linux 宿主机的 ALSA 列表不变。
- 缺少设备开关时默认启用听筒、有线耳机及蓝牙 SCO 可用路由。耳机与 SCO 只有连接时才成为可用外设。默认保留扬声器和内置麦克风。没有地址信息时默认将第二支内置麦克风映射至背面。最多 32 支，单支名称受 Android HAL 限制为 31 字节。
- 所有路由共用原来的虚拟 PCM 通道。输出为 48 kHz 双声道，输入端接收 48 kHz 单声道，均为 16 位 PCM。原有本机音频转发接口为 @pp-audio-out 和 @pp-audio-in。本配置不会增加实体音频接口、独立收音通道或提供蓝牙配对与无线传输。
- 管家生成的文件位于数据目录下的 `phones/<id>/audio/`。切勿把不可信包里的二进制或任意 XML 直接挂进系统。导入器只读取已支持的参数，路由 XML 由管家生成。

## 构建与验证

编译管理页后运行 `bash agent/build.sh`。需要 Go、Clang、LLD、Android NDK r27c 和 Python 3。可通过 PP_NDK 指向已有 NDK。已有两种位数的同版本音频库时可设置 PP_AUDIO_PREBUILT=1 复用 host/audio/out 产物。管家内嵌了音频库和导入脚本，升级时需保留这套改动。

在 agent 目录运行 `go test ./...`。test_profile.c 可用 NDK 的两个 Android API 35 目标编译，链接 -ldl。在挂好配置与对应库的独立 Android 测试环境中运行测试程序，参数依次为预期模块名称和内置麦克风数量。仅在隔离环境运行，避免与正在运行的音频服务争用本机通道。
