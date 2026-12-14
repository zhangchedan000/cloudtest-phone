#include "provider.h"
#include <algorithm>
#include <cstdio>
#include <dlfcn.h>
using namespace android::google_camera_hal;
namespace android::google_camera_hal {
class CameraDeviceHwl { public: virtual ~CameraDeviceHwl() = default; };
}
int main(int argc, char**argv) {
  void* lib=dlopen("libgooglecamerahwl_impl.so",RTLD_NOW);
  if (!lib) {fprintf(stderr,"%s\n",dlerror());return 1;}
  auto create = reinterpret_cast<CreateCameraProviderHwl_t>(dlsym(lib,"CreateCameraProviderHwl"));
  if (!create || argc!=2) return 2;
  std::unique_ptr<CameraProviderHwl> provider(create());
  if (!provider) return 3;
  std::vector<uint32_t> ids;
  if (provider->GetVisibleCameraIds(&ids)) return 4;
  std::sort(ids.begin(),ids.end());
  printf("IDs:");
  for(auto id:ids) {
    printf(" %u",id); fflush(stdout);
    std::unique_ptr<CameraDeviceHwl> device;
    if(provider->CreateCameraDeviceHwl(id,&device) || !device) return 5;
  }
  puts("");
  return ids.size()==atoi(argv[1])?0:6;
}
