/*
 * Copyright (C) 2019 The Android Open Source Project
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *      http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Adapted from AOSP android15-release, hardware/google/camera:
// common/hal/hwl_interface/camera_provider_hwl.h and
// devices/EmulatedCamera/hwl/EmulatedCameraProviderHWLImpl.h.
// Keep the platform ABI. Unused dependencies are forward declared.
// Only the additional LoadCameras method is new.
#pragma once
#include <__config_site>
#undef _LIBCPP_ABI_NAMESPACE
#define _LIBCPP_ABI_NAMESPACE __1
#include <cstdint>
#include <functional>
#include <future>
#include <unordered_map>
#include <unordered_set>
#include <vector>
#include <json/reader.h>
namespace android {
using status_t = int32_t;
namespace google_camera_hal {
class CameraBufferAllocatorHwl;
class CameraDeviceHwl;
class HalCameraMetadata;
struct VendorTagSection;
struct CameraIdAndStreamConfiguration;
struct HwlCameraProviderCallback;
enum class DeviceState : uint64_t;
enum class CameraDeviceStatus : uint32_t;
enum class TorchModeStatus : uint32_t;
using HwlTorchModeStatusChangeFunc = std::function<void(uint32_t,TorchModeStatus)>;
using HwlPhysicalCameraDeviceStatusChangeFunc = std::function<void(uint32_t,uint32_t,CameraDeviceStatus)>;
class CameraProviderHwl {
 public:
  virtual ~CameraProviderHwl() = default;

  // Set camera provider callback functions to camera HWL.
  virtual status_t SetCallback(const HwlCameraProviderCallback& callback) = 0;

  // Trigger a deferred callback (such as physical camera avail/unavail) right
  // after setCallback() is called.
  virtual status_t TriggerDeferredCallbacks() = 0;

  // Get all vendor tags supported by devices. The tags are grouped into
  // sections.
  virtual status_t GetVendorTags(
      std::vector<VendorTagSection>* vendor_tag_sections) = 0;

  // Return the camera IDs that are visible to camera framework.
  virtual status_t GetVisibleCameraIds(
      std::vector<std::uint32_t>* camera_ids) = 0;

  // Check if the combinations of camera ids and corresponding stream
  // configurations are supported.
  virtual status_t IsConcurrentStreamCombinationSupported(
      const std::vector<CameraIdAndStreamConfiguration>&, bool*) = 0;

  // Return the combinations of camera ids that can stream concurrently with
  // guaranteed stream combinations
  virtual status_t GetConcurrentStreamingCameraIds(
      std::vector<std::unordered_set<uint32_t>>* combinations) = 0;

  // Return if setting torch mode API is supported. Not all camera devices
  // support torch mode so enabling torch mode for a devices is okay to
  // fail if the camera device doesn't support torch mode.
  virtual bool IsSetTorchModeSupported() = 0;

  // Create a camera device HWL for camera_id.
  virtual status_t CreateCameraDeviceHwl(
      uint32_t camera_id,
      std::unique_ptr<CameraDeviceHwl>* camera_device_hwl) = 0;

  // Create a camera buffer allocator, if HWL didn't support vendor buffer
  // allocator, need return INVALID_OPERATION.
  virtual status_t CreateBufferAllocatorHwl(
      std::unique_ptr<CameraBufferAllocatorHwl>* camera_buffer_allocator_hwl) = 0;

  virtual status_t NotifyDeviceStateChange(DeviceState device_state) = 0;
};
typedef CameraProviderHwl* (*CreateCameraProviderHwl_t)();
}  // namespace google_camera_hal
using google_camera_hal::CameraBufferAllocatorHwl;
using google_camera_hal::CameraDeviceHwl;
using google_camera_hal::CameraDeviceStatus;
using google_camera_hal::CameraIdAndStreamConfiguration;
using google_camera_hal::CameraProviderHwl;
using google_camera_hal::DeviceState;
using google_camera_hal::HalCameraMetadata;
using google_camera_hal::HwlCameraProviderCallback;
using google_camera_hal::HwlPhysicalCameraDeviceStatusChangeFunc;
using google_camera_hal::HwlTorchModeStatusChangeFunc;
using google_camera_hal::VendorTagSection;

class EmulatedCameraProviderHwlImpl : public CameraProviderHwl {
 public:
  // Return a unique pointer to EmulatedCameraProviderHwlImpl. Calling Create()
  // again before the previous one is destroyed will fail.
  static std::unique_ptr<EmulatedCameraProviderHwlImpl> Create();

  virtual ~EmulatedCameraProviderHwlImpl();
  bool LoadCameras(const Json::Value& cameras);

  // Override functions in CameraProviderHwl.
  status_t SetCallback(const HwlCameraProviderCallback& callback) override;
  status_t TriggerDeferredCallbacks() override;

  status_t GetVendorTags(
      std::vector<VendorTagSection>* vendor_tag_sections) override;

  status_t GetVisibleCameraIds(std::vector<std::uint32_t>* camera_ids) override;

  bool IsSetTorchModeSupported() override {
    return true;
  }

  status_t GetConcurrentStreamingCameraIds(
      std::vector<std::unordered_set<uint32_t>>*) override;

  status_t IsConcurrentStreamCombinationSupported(
      const std::vector<CameraIdAndStreamConfiguration>&, bool*) override;

  status_t CreateCameraDeviceHwl(
      uint32_t camera_id,
      std::unique_ptr<CameraDeviceHwl>* camera_device_hwl) override;

  status_t CreateBufferAllocatorHwl(std::unique_ptr<CameraBufferAllocatorHwl>*
                                        camera_buffer_allocator_hwl) override;

  status_t NotifyDeviceStateChange(DeviceState device_state) override;
  // End of override functions in CameraProviderHwl.

 private:
  status_t Initialize();
  uint32_t ParseCharacteristics(const Json::Value& root, ssize_t id);
  status_t GetTagFromName(const char* name, uint32_t* tag);
  status_t WaitForQemuSfFakeCameraPropertyAvailable();
  bool SupportsMandatoryConcurrentStreams(uint32_t camera_id);

  std::vector<std::unique_ptr<HalCameraMetadata>> static_metadata_;
  // Logical to physical camera Id mapping. Empty value vector in case
  // of regular non-logical device.
  std::unordered_map<uint32_t, std::vector<std::pair<CameraDeviceStatus, uint32_t>>> camera_id_map_;
  HwlTorchModeStatusChangeFunc torch_cb_;
  HwlPhysicalCameraDeviceStatusChangeFunc physical_camera_status_cb_;

  std::mutex status_callback_future_lock_;
  std::future<void> status_callback_future_;
  void WaitForStatusCallbackFuture();
  void NotifyPhysicalCameraUnavailable();
};

}  // namespace android
