// Exercise the vendor Google Camera HAL entry point and read actual characteristics.
#include "provider.h"
#include <camera/NdkCameraMetadataTags.h>
#include <cstdio>
struct camera_metadata_ro_entry {
    size_t index;
    uint32_t tag;
    uint8_t type;
    size_t count;
    union { const uint8_t *u8; const int32_t *i32; const float *f; } data;
};
namespace android::google_camera_hal {
class HalCameraMetadata {
 public:
    virtual ~HalCameraMetadata();
    int Get(uint32_t tag, camera_metadata_ro_entry* entry) const;
};
class CameraDevice {
 public:
    virtual ~CameraDevice();
    int GetCameraCharacteristics(std::unique_ptr<HalCameraMetadata>*);
};
class CameraProvider {
 public:
    static std::unique_ptr<CameraProvider> Create(std::unique_ptr<CameraProviderHwl>);
    virtual ~CameraProvider();
    int GetCameraIdList(std::vector<uint32_t>*) const;
    int CreateCameraDevice(uint32_t, std::unique_ptr<CameraDevice>*);
};
}
using namespace android::google_camera_hal;
int main() {
    auto provider = CameraProvider::Create(nullptr);
    if (!provider) return 2;
    std::vector<uint32_t> ids;
    if (provider->GetCameraIdList(&ids) || ids.empty()) return 3;
    for (auto id : ids) {
        std::unique_ptr<CameraDevice> d;
        std::unique_ptr<HalCameraMetadata> m;
        if (provider->CreateCameraDevice(id,&d) || !d) return 4;
        if (d->GetCameraCharacteristics(&m) || !m) return 5;
        camera_metadata_ro_entry facing{},size{},lens{},rotation{},aperture{};
        if (m->Get(ACAMERA_LENS_FACING,&facing) || facing.count<1 ||
            m->Get(ACAMERA_SENSOR_INFO_PIXEL_ARRAY_SIZE,&size) || size.count<2 ||
            m->Get(ACAMERA_LENS_INFO_AVAILABLE_FOCAL_LENGTHS,&lens) || lens.count<1 ||
            m->Get(ACAMERA_LENS_INFO_AVAILABLE_APERTURES,&aperture) || aperture.count<1 ||
            m->Get(ACAMERA_SENSOR_ORIENTATION,&rotation) || rotation.count<1) return 6;
        printf("%u %u %d %d %.6f %.6f %d\n",id,*facing.data.u8,size.data.i32[0],size.data.i32[1],*lens.data.f,*aperture.data.f,*rotation.data.i32);
        fflush(stdout);
    }
    return 0;
}
