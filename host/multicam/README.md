# 按机型配置虚拟摄像头

机型包导入器合并 camera.json 和 device_info.json 的 camera.cameras。同一编号和朝向优先使用 camera.json 的标定，另一份文件补充缺失数据。没有 cameraId 时按列表中的位置编号。相同朝向、分辨率和焦距的两条记录仍可对应不同镜头。

已有机型 JSON 可直接使用顶层 cameras 数组，也可从 values.cameras 导入。以下为三路示例。

```json
{
  "id": "sample-phone",
  "values": {"model": "Sample"},
  "cameras": [
    {"cameraId":"0","facing":"back","width":4096,"height":3072,"focalLengths":[5.59],"apertures":[1.8],"orientation":90},
    {"cameraId":"1","facing":"front","width":2304,"height":1728,"orientation":270},
    {"cameraId":"2","facing":"back","width":3200,"height":2400,"focalLengths":[1.68],"apertures":[2.2],"orientation":90}
  ]
}
```

- 导入后在下次完整开机时生效。每条有效记录按列表顺序注册为一个独立的 Android 相机 ID，从 0 连续编号。原 cameraId 和 parentId 保留在机型档案中。多镜头作为独立虚拟设备提供，不实现原厂多摄融合、光学变焦或多个独立视频源。应用可以只显示部分镜头。
- Android 15/16 的现有 Q1 镜像中，普通后置加前置仍使用原提供程序。其他排列使用扩展模块，按镜头生成只读配置。没有参数则使用默认前后摄。未知版本的相机库或超过 32 个镜头时记录警告并使用基础前后摄。新镜像需要先验证 C++ 接口和设备枚举，再更新兼容列表。
- 传感器尺寸和输出格式受模拟相机限制，缺失参数按基础模板补充。像素尺寸超出 640×480 至 12000×12000 范围时保留模板尺寸。焦距、光圈、旋转方向和感光元件物理尺寸可选。导入数据不能提供可执行模块。

## 编译和测试

使用 Android NDK r27c，配置 PP_NDK 并把 NDK 工具链 bin 目录加入 PATH。运行 bash host/multicam/build.sh。管家只打包 out/libprism_camera.so。其余同名库只用于链接，运行时使用 Android 镜像内的库。PP_CAMERA_PREBUILT=1 可复用之前生成的模块。

python3 host/models/test_camera.py 检查导入。agent 目录中运行 go test ./... 检查配置生成。在隔离的 Android 容器中按 cameraBinds 的结果挂载后，可用 out/test-camera 加预期数量检查底层设备创建，用 out/verify-camera 通过 Google Camera HAL 读取每个编号的朝向、像素尺寸、焦距、光圈和旋转方向。该测试不启动相机应用，也不采集图像。

provider.h 依据 AOSP android15-release 的 Google Camera HWL 声明整理，保留原许可证。include/json 为 AOSP external/jsoncpp 的 1.9.5 头文件，许可证见同目录 LICENSE。
