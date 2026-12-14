// Extend the AOSP emulator provider with one public camera for each profile entry.
// The original HWL still parses, validates and opens every sensor.
#include "provider.h"
#include <android/log.h>
#include <cstdio>
namespace android {
bool EmulatedCameraProviderHwlImpl::LoadCameras(const Json::Value& cameras) {
  if (!cameras.isArray() || cameras.size() == 0 || cameras.size() > 32 ||
      camera_id_map_.size() != 2 || !camera_id_map_.count(0) || !camera_id_map_.count(1) ||
      static_metadata_.size() != 4) return false;
  // Both original files have single-sensor objects. The AOSP parser preallocates
  // four slots and appends when the requested index is -1.
  for (uint32_t i = 0; i < cameras.size(); ++i) {
    if (!cameras[i].isObject()) return false;
    const ssize_t slot = i < static_metadata_.size() ? static_cast<ssize_t>(i) : -1;
    if (ParseCharacteristics(cameras[i], slot) != i) return false;
  }
  camera_id_map_.clear();
  for (uint32_t i = 0; i < cameras.size(); ++i) camera_id_map_.try_emplace(i);
  return true;
}
extern "C" __attribute__((visibility("default"))) CameraProviderHwl* CreateCameraProviderHwl() {
  auto provider = EmulatedCameraProviderHwlImpl::Create();
  if (!provider) return nullptr;
  FILE *f = fopen("/vendor/etc/config/prism_cameras.json", "re");
  if (!f) return provider.release();
  std::string input;
  char buf[8192];
  size_t n;
  while ((n = fread(buf, 1, sizeof(buf), f)) && input.size() <= 2*1024*1024)
    input.append(buf, n);
  bool complete = feof(f) && input.size() <= 2*1024*1024;
  fclose(f);
  Json::Value config;
  Json::CharReaderBuilder builder;
  std::unique_ptr<Json::CharReader> reader(builder.newCharReader());
  std::string errors;
  if (!complete || !reader->parse(input.data(), input.data()+input.size(), &config, &errors)
      || !provider->LoadCameras(config)) {
    __android_log_print(ANDROID_LOG_ERROR, "PrismCamera", "Invalid camera list; restoring base configuration");
    return EmulatedCameraProviderHwlImpl::Create().release();
  }
  return provider.release();
}
} // namespace android
