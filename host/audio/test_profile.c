// NDK smoke test for a disposable container with the profile and both ABIs mounted.
#include <hardware/audio.h>
#include <dlfcn.h>
#include <assert.h>
#include <stdio.h>
#include <string.h>
#include <stdlib.h>
int main(int argc, char **argv) {
    assert(argc == 3);
    void *so = dlopen(sizeof(void *) == 8 ? "/vendor/lib64/hw/audio.primary.default.so" :
                                          "/vendor/lib/hw/audio.primary.default.so", RTLD_NOW);
    if (!so) { fprintf(stderr, "%s\n", dlerror()); return 1; }
    hw_module_t *module = dlsym(so, "HMI");
    assert(module && !strcmp(module->name, argv[1]));
    audio_hw_device_t *dev = NULL;
    assert(audio_hw_device_open(module, &dev) == 0);
    size_t count = 0;
    assert(!dev->get_microphones(dev, NULL, &count) && count == atoi(argv[2]));
    struct audio_microphone_characteristic_t mic;
    count = 1;
    assert(!dev->get_microphones(dev, &mic, &count) && count == 1);
    dev->dump(dev, 1);
    struct audio_config cfg = {.sample_rate=48000, .channel_mask=AUDIO_CHANNEL_OUT_STEREO,
                               .format=AUDIO_FORMAT_PCM_16_BIT};
    struct audio_stream_out *out = NULL;
    assert(!dev->open_output_stream(dev, 0, AUDIO_DEVICE_OUT_SPEAKER, 0, &cfg, &out, ""));
    char buf[1920] = {0};
    for (int i = 1; i <= 32; i *= 2) {
        char request[32];
        snprintf(request, sizeof(request), "routing=%d", i);
        assert(!out->common.set_parameters(&out->common, request));
        char *route = out->common.get_parameters(&out->common, "routing");
        assert(!strcmp(route, request));
        free(route);
        assert(out->write(out, buf, sizeof(buf)) == sizeof(buf));
    }
    dev->close_output_stream(dev, out);
    cfg.channel_mask = AUDIO_CHANNEL_IN_MONO;
    struct audio_stream_in *in = NULL;
    assert(!dev->open_input_stream(dev, 0, AUDIO_DEVICE_IN_BUILTIN_MIC, &cfg, &in, 0, "", 0));
    assert(!in->get_active_microphones(in, &mic, &count) && count == 1);
    assert(in->read(in, buf, sizeof(buf)) == sizeof(buf));
    dev->close_input_stream(dev, in);
    audio_hw_device_close(dev);
    puts("PASS");
    return 0;
}
