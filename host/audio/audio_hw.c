/*
 * Copyright (C) 2011 The Android Open Source Project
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

/*
 * 云测机（prism-phone）修改版，2026-12-07：在 AOSP 默认空壳声卡驱动（hardware/libhardware/modules/audio/audio_hw.c）
 * 基础上，把「内置扬声器」放出的声音、「内置麦克风」要录的声音接到手机里两个只有本机特权进程能连的通道上，
 * 管家程序经这两个通道把声音送到电脑 / 从电脑送进来（见 host/audio/README.md）：
 *   @pp-audio-out  连上的客户端收到扬声器正在放的声音：PCM s16le、48000 Hz、立体声，连续字节流。
 *   @pp-audio-in   连上的客户端往里写麦克风声音：PCM s16le、48000 Hz、单声道，连续字节流。
 * 只接受 root（0）和 shell（2000）连接（SO_PEERCRED 校验）。没人连时行为和原空壳驱动完全一样
 * （放音按实时速度丢弃，录音给静音）。计时方式沿用原驱动，绝不因为通道那头慢而卡住音频线程。
 */

#define _GNU_SOURCE
#define LOG_TAG "audio_hw_default"
//#define LOG_NDEBUG 0

#include <stdio.h>
#include <float.h>
#include <stdatomic.h>
#include <errno.h>
#include <stddef.h>
#include <fcntl.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <malloc.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include <log/log.h>

#include <hardware/audio.h>
#include <hardware/hardware.h>
#include <system/audio.h>

#define STUB_DEFAULT_SAMPLE_RATE   48000
#define STUB_DEFAULT_AUDIO_FORMAT  AUDIO_FORMAT_PCM_16_BIT

#define STUB_INPUT_BUFFER_MILLISECONDS  20
#define STUB_INPUT_DEFAULT_CHANNEL_MASK AUDIO_CHANNEL_IN_STEREO

#define STUB_OUTPUT_BUFFER_MILLISECONDS  10
#define STUB_OUTPUT_DEFAULT_CHANNEL_MASK AUDIO_CHANNEL_OUT_STEREO

struct stub_audio_device {
    struct audio_hw_device device;
};

struct stub_stream_out {
    struct audio_stream_out stream;
    int64_t last_write_time_us;
    uint32_t sample_rate;
    audio_channel_mask_t channel_mask;
    audio_format_t format;
    size_t frame_count;
    _Atomic uint32_t route;
};

struct stub_stream_in {
    struct audio_stream_in stream;
    int64_t last_read_time_us;
    uint32_t sample_rate;
    audio_channel_mask_t channel_mask;
    audio_format_t format;
    size_t frame_count;
    _Atomic uint32_t route;
};

/* ===================== 云测机：声音通道 ===================== */

// Only the manager writes this read-only file. Load it before libhardware reads
// HMI, once per audio service. No config I/O occurs on the PCM threads.
static char profile_name[192] = "Prism Virtual Audio";
static char profile_author[128] = "Prism Phone / AOSP";
typedef struct audio_microphone_characteristic_t mic_t;
static mic_t mics[AUDIO_MICROPHONE_MAX_COUNT];
static size_t mic_count;

static float read_level(const char *s) {
    char *end;
    float value = strtof(s, &end);
    return end != s && !*end && value >= -500 && value <= 500 ? value : -FLT_MAX;
}

static void read_profile(void) __attribute__((constructor));
static void read_profile(void) {
    FILE *f = fopen("/vendor/etc/prism_audio.conf", "re");
    if (!f) return;
    char line[512];
    if (!fgets(line, sizeof(line), f)) goto done;
    line[strcspn(line, "\r\n")] = 0;
    if (*line) strlcpy(profile_name, line, sizeof(profile_name));
    if (!fgets(line, sizeof(line), f)) goto done;
    line[strcspn(line, "\r\n")] = 0;
    if (*line) strlcpy(profile_author, line, sizeof(profile_author));
    while (mic_count < AUDIO_MICROPHONE_MAX_COUNT && fgets(line, sizeof(line), f)) {
        unsigned rear, location, direction;
        char min[32], max[32], sens[32], desc[AUDIO_MICROPHONE_ID_MAX_LEN];
        if (sscanf(line, "%1u %1u %1u %31s %31s %31s %31[^\r\n]",
                   &rear, &location, &direction, min, max, sens, desc) != 7 ||
            rear > 1 || location > 3 || direction > 5) continue;
        mic_t *m = &mics[mic_count];
        strlcpy(m->device_id, desc, sizeof(m->device_id));
        m->device = rear ? AUDIO_DEVICE_IN_BACK_MIC : AUDIO_DEVICE_IN_BUILTIN_MIC;
        strlcpy(m->address, rear ? AUDIO_BACK_MICROPHONE_ADDRESS :
                                  AUDIO_BOTTOM_MICROPHONE_ADDRESS, sizeof(m->address));
        m->location = location;
        m->directionality = direction;
        m->index_in_the_group = mic_count++;
        m->min_spl = read_level(min);
        m->max_spl = read_level(max);
        m->sensitivity = read_level(sens);
        m->geometric_location = (struct audio_microphone_coordinate){
            -FLT_MAX, -FLT_MAX, -FLT_MAX};
    }
done:
    fclose(f);
}

static int list_mics(mic_t *array, size_t *count, audio_devices_t route, unsigned channels) {
    if (!count) return -EINVAL;
    if (!mic_count) return -ENOSYS;
    size_t limit = array ? *count : 0, n = 0;
    for (size_t i = 0; i < mic_count; ++i) {
        if (route && mics[i].device != route) continue;
        if (limit && n == limit) break;
        if (limit) {
            array[n] = mics[i];
            for (unsigned c = 0; c < channels && c < AUDIO_CHANNEL_COUNT_MAX; ++c)
                array[n].channel_mapping[c] = AUDIO_MICROPHONE_CHANNEL_MAPPING_PROCESSED;
        }
        n++;
        if (channels) break; // the virtual capture stream has a single PCM source
    }
    *count = n;
    return n ? 0 : -ENOSYS;
}

static int get_mics(const struct audio_hw_device *dev, mic_t *array, size_t *count) {
    return list_mics(array, count, 0, 0);
}

static int active_mics(const struct audio_stream_in *stream, mic_t *array, size_t *count) {
    const struct stub_stream_in *in = (const struct stub_stream_in *)stream;
    return list_mics(array, count, atomic_load(&in->route),
                     audio_channel_count_from_in_mask(in->channel_mask));
}

// Legacy 2.0 primary routes are selected through set_parameters("routing=...").
static void update_route(_Atomic uint32_t *route, const char *params) {
    for (const char *p = params; p && *p; ) {
        if (!strncmp(p, "routing=", 8)) {
            char *end;
            long long v = strtoll(p + 8, &end, 0);
            if (end != p+8 && (!*end || *end == ';') && v >= INT32_MIN && v <= UINT32_MAX)
                atomic_store(route, (uint32_t)v);
            return;
        }
        p = strchr(p, ';');
        if (p) ++p;
    }
}

static char *route_params(uint32_t route, const char *keys) {
    char result[32] = "";
    if (keys && !strcmp(keys, "routing"))
        snprintf(result, sizeof(result), "routing=%d", (int32_t)route);
    return strdup(result);
}

#define PP_RATE 48000
#define PP_SHELL_UID 2000
#define PP_IN_RING PP_RATE              /* 麦克风缓冲最多 1 秒 */
#define PP_IN_MAX_LAG (PP_RATE * 15 / 100) /* 攒超过 0.15 秒就丢旧的，只留 PP_IN_KEEP */
#define PP_IN_KEEP (PP_RATE * 6 / 100)

static pthread_mutex_t pp_lock = PTHREAD_MUTEX_INITIALIZER;
static pthread_once_t pp_once = PTHREAD_ONCE_INIT;

/* 扬声器：当前客户端 + 上次没发完的尾巴（保证按整帧对齐，只整块丢） */
static int pp_out_fd = -1;
static uint8_t pp_out_pend[16384];
static size_t pp_out_pend_len;

/* 麦克风：48k 单声道环形缓冲 */
static int pp_in_fd = -1;
static int16_t pp_in_ring[PP_IN_RING];
static size_t pp_in_head; /* 最旧一个采样的位置 */
static size_t pp_in_len;  /* 缓冲里的采样数 */

static int pp_listen(const char *name)
{
    int fd = socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (fd < 0)
        return -1;
    struct sockaddr_un a;
    memset(&a, 0, sizeof(a));
    a.sun_family = AF_UNIX;
    size_t n = strlen(name);
    memcpy(a.sun_path + 1, name, n); /* 抽象命名空间：sun_path[0] = 0，不落文件 */
    socklen_t len = (socklen_t)(offsetof(struct sockaddr_un, sun_path) + 1 + n);
    if (bind(fd, (struct sockaddr *)&a, len) < 0 || listen(fd, 2) < 0) {
        ALOGE("pp: 通道 %s 开不了：%s", name, strerror(errno));
        close(fd);
        return -1;
    }
    return fd;
}

/* 只放行 root / shell */
static int pp_accept(int lfd)
{
    int fd = accept4(lfd, NULL, NULL, SOCK_CLOEXEC);
    if (fd < 0)
        return -1;
    struct ucred cr;
    socklen_t l = sizeof(cr);
    if (getsockopt(fd, SOL_SOCKET, SO_PEERCRED, &cr, &l) < 0 ||
        (cr.uid != 0 && cr.uid != PP_SHELL_UID)) {
        ALOGW("pp: 拒绝 uid %d 连接", (int)cr.uid);
        close(fd);
        return -1;
    }
    return fd;
}

static void *pp_out_thread(void *arg)
{
    (void)arg;
    int lfd;
    while ((lfd = pp_listen("pp-audio-out")) < 0)
        sleep(5);
    for (;;) {
        int fd = pp_accept(lfd);
        if (fd < 0) {
            usleep(100000);
            continue;
        }
        fcntl(fd, F_SETFL, fcntl(fd, F_GETFL) | O_NONBLOCK);
        pthread_mutex_lock(&pp_lock);
        if (pp_out_fd >= 0)
            close(pp_out_fd); /* 新连接顶掉旧的 */
        pp_out_fd = fd;
        pp_out_pend_len = 0;
        pthread_mutex_unlock(&pp_lock);
        ALOGI("pp: 扬声器通道已连接");
    }
    return NULL;
}

static void pp_in_push(const int16_t *s, size_t n)
{
    pthread_mutex_lock(&pp_lock);
    for (size_t i = 0; i < n; i++) {
        if (pp_in_len == PP_IN_RING) { /* 满了丢最旧的 */
            pp_in_head = (pp_in_head + 1) % PP_IN_RING;
            pp_in_len--;
        }
        pp_in_ring[(pp_in_head + pp_in_len) % PP_IN_RING] = s[i];
        pp_in_len++;
    }
    pthread_mutex_unlock(&pp_lock);
}

static void *pp_in_reader(void *arg)
{
    int fd = (int)(intptr_t)arg;
    uint8_t buf[8192 + 1];
    size_t carry = 0; /* 上次剩下的半个采样 */
    for (;;) {
        ssize_t n = read(fd, buf + carry, sizeof(buf) - 1 - carry);
        if (n <= 0)
            break;
        size_t total = carry + (size_t)n;
        size_t whole = total & ~(size_t)1;
        int16_t samples[4096];
        memcpy(samples, buf, whole);
        pp_in_push(samples, whole / 2);
        carry = total - whole;
        if (carry)
            buf[0] = buf[whole];
    }
    pthread_mutex_lock(&pp_lock);
    if (pp_in_fd == fd) {
        pp_in_fd = -1;
        pp_in_len = 0;
    }
    pthread_mutex_unlock(&pp_lock);
    close(fd);
    ALOGI("pp: 麦克风通道已断开");
    return NULL;
}

static void *pp_in_thread(void *arg)
{
    (void)arg;
    int lfd;
    while ((lfd = pp_listen("pp-audio-in")) < 0)
        sleep(5);
    for (;;) {
        int fd = pp_accept(lfd);
        if (fd < 0) {
            usleep(100000);
            continue;
        }
        pthread_mutex_lock(&pp_lock);
        if (pp_in_fd >= 0)
            shutdown(pp_in_fd, SHUT_RDWR); /* 新连接顶掉旧的：旧读线程读到结尾自己收尾 */
        pp_in_fd = fd;
        pp_in_len = 0;
        pthread_mutex_unlock(&pp_lock);
        pthread_t t;
        if (pthread_create(&t, NULL, pp_in_reader, (void *)(intptr_t)fd) == 0)
            pthread_detach(t);
        else
            close(fd);
        ALOGI("pp: 麦克风通道已连接");
    }
    return NULL;
}

static void pp_start(void)
{
    pthread_t t;
    if (pthread_create(&t, NULL, pp_out_thread, NULL) == 0)
        pthread_detach(t);
    if (pthread_create(&t, NULL, pp_in_thread, NULL) == 0)
        pthread_detach(t);
}

/* 扬声器放出的一块（PCM16、任意采样率 / 声道）→ 48k 立体声 → 发给客户端；发不动就整块丢，绝不阻塞 */
static void pp_out_send(const void *buffer, size_t bytes, uint32_t rate, int channels)
{
    if (channels < 1 || rate == 0)
        return;
    pthread_mutex_lock(&pp_lock);
    int fd = pp_out_fd;
    if (fd < 0) {
        pthread_mutex_unlock(&pp_lock);
        return;
    }
    if (pp_out_pend_len) { /* 先把上次的尾巴发完；发不完这一块就丢 */
        ssize_t n = send(fd, pp_out_pend, pp_out_pend_len, MSG_DONTWAIT | MSG_NOSIGNAL);
        if (n < 0 && errno != EAGAIN && errno != EWOULDBLOCK)
            goto drop_client;
        if (n > 0) {
            memmove(pp_out_pend, pp_out_pend + n, pp_out_pend_len - (size_t)n);
            pp_out_pend_len -= (size_t)n;
        }
        if (pp_out_pend_len) {
            pthread_mutex_unlock(&pp_lock);
            return;
        }
    }
    const int16_t *src = (const int16_t *)buffer;
    size_t in_frames = bytes / (size_t)(2 * channels);
    size_t out_frames = (size_t)((uint64_t)in_frames * PP_RATE / rate);
    int16_t tmp[4096 * 2];
    size_t done = 0;
    while (done < out_frames) {
        size_t chunk = out_frames - done;
        if (chunk > 4096)
            chunk = 4096;
        for (size_t i = 0; i < chunk; i++) {
            size_t j = (size_t)((uint64_t)(done + i) * rate / PP_RATE);
            if (j >= in_frames)
                j = in_frames - 1;
            const int16_t *f = src + j * (size_t)channels;
            tmp[2 * i] = f[0];
            tmp[2 * i + 1] = channels > 1 ? f[1] : f[0];
        }
        size_t len = chunk * 4;
        ssize_t n = send(fd, tmp, len, MSG_DONTWAIT | MSG_NOSIGNAL);
        if (n < 0) {
            if (errno == EAGAIN || errno == EWOULDBLOCK)
                break; /* 客户端慢：这块丢掉 */
            goto drop_client;
        }
        if ((size_t)n < len) { /* 只发出一部分：剩下的记成尾巴，保证对齐 */
            size_t rest = len - (size_t)n;
            if (rest > sizeof(pp_out_pend))
                goto drop_client;
            memcpy(pp_out_pend, (uint8_t *)tmp + n, rest);
            pp_out_pend_len = rest;
            break;
        }
        done += chunk;
    }
    pthread_mutex_unlock(&pp_lock);
    return;
drop_client:
    close(fd);
    pp_out_fd = -1;
    pp_out_pend_len = 0;
    pthread_mutex_unlock(&pp_lock);
    ALOGI("pp: 扬声器通道已断开");
}

/* 录音：从麦克风缓冲取声音填到 buffer（PCM16、任意采样率 / 声道）；不够的补静音 */
static void pp_in_fill(void *buffer, size_t bytes, uint32_t rate, int channels)
{
    memset(buffer, 0, bytes);
    if (channels < 1 || rate == 0)
        return;
    pthread_mutex_lock(&pp_lock);
    if (pp_in_fd < 0 && pp_in_len == 0) {
        pthread_mutex_unlock(&pp_lock);
        return;
    }
    if (pp_in_len > PP_IN_MAX_LAG) { /* 攒多了（录音 App 停过一会儿）：丢旧的，别越录越晚 */
        size_t skip = pp_in_len - PP_IN_KEEP;
        pp_in_head = (pp_in_head + skip) % PP_IN_RING;
        pp_in_len -= skip;
    }
    int16_t *dst = (int16_t *)buffer;
    size_t frames = bytes / (size_t)(2 * channels);
    size_t pos = 0; /* 已用掉的 48k 采样数 */
    for (size_t i = 0; i < frames; i++) {
        size_t end = (size_t)((uint64_t)(i + 1) * PP_RATE / rate);
        int32_t sum = 0;
        int cnt = 0;
        for (; pos < end && pos < pp_in_len; pos++, cnt++)
            sum += pp_in_ring[(pp_in_head + pos) % PP_IN_RING];
        if (pos < end)
            pos = end; /* 缓冲不够：后面都是静音 */
        int16_t v = cnt ? (int16_t)(sum / cnt) : 0;
        for (int c = 0; c < channels; c++)
            dst[i * (size_t)channels + (size_t)c] = v;
    }
    size_t used = pos < pp_in_len ? pos : pp_in_len;
    pp_in_head = (pp_in_head + used) % PP_IN_RING;
    pp_in_len -= used;
    pthread_mutex_unlock(&pp_lock);
}

/* ===================== 以下为原驱动（只在 out_write / in_read / adev_open 接上通道） ===================== */

static uint32_t out_get_sample_rate(const struct audio_stream *stream)
{
    const struct stub_stream_out *out = (const struct stub_stream_out *)stream;

    ALOGV("out_get_sample_rate: %u", out->sample_rate);
    return out->sample_rate;
}

static int out_set_sample_rate(struct audio_stream *stream, uint32_t rate)
{
    struct stub_stream_out *out = (struct stub_stream_out *)stream;

    ALOGV("out_set_sample_rate: %d", rate);
    out->sample_rate = rate;
    return 0;
}

static size_t out_get_buffer_size(const struct audio_stream *stream)
{
    const struct stub_stream_out *out = (const struct stub_stream_out *)stream;
    size_t buffer_size = out->frame_count *
                         audio_stream_out_frame_size(&out->stream);

    ALOGV("out_get_buffer_size: %zu", buffer_size);
    return buffer_size;
}

static audio_channel_mask_t out_get_channels(const struct audio_stream *stream)
{
    const struct stub_stream_out *out = (const struct stub_stream_out *)stream;

    ALOGV("out_get_channels: %x", out->channel_mask);
    return out->channel_mask;
}

static audio_format_t out_get_format(const struct audio_stream *stream)
{
    const struct stub_stream_out *out = (const struct stub_stream_out *)stream;

    ALOGV("out_get_format: %d", out->format);
    return out->format;
}

static int out_set_format(struct audio_stream *stream, audio_format_t format)
{
    struct stub_stream_out *out = (struct stub_stream_out *)stream;

    ALOGV("out_set_format: %d", format);
    out->format = format;
    return 0;
}

static int out_standby(struct audio_stream *stream)
{
    ALOGV("out_standby");
    // out->last_write_time_us = 0; unnecessary as a stale write time has same effect
    return 0;
}

static int out_dump(const struct audio_stream *stream, int fd)
{
    dprintf(fd, "out route: 0x%x\n", atomic_load(&((const struct stub_stream_out *)stream)->route));
    return 0;
}

static int out_set_parameters(struct audio_stream *stream, const char *kvpairs)
{
    update_route(&((struct stub_stream_out *)stream)->route, kvpairs);
    return 0;
}

static char * out_get_parameters(const struct audio_stream *stream, const char *keys)
{
    return route_params(atomic_load(&((const struct stub_stream_out *)stream)->route), keys);
}

static uint32_t out_get_latency(const struct audio_stream_out *stream)
{
    ALOGV("out_get_latency");
    return STUB_OUTPUT_BUFFER_MILLISECONDS;
}

static int out_set_volume(struct audio_stream_out *stream, float left,
                          float right)
{
    ALOGV("out_set_volume: Left:%f Right:%f", left, right);
    return 0;
}

static ssize_t out_write(struct audio_stream_out *stream, const void* buffer,
                         size_t bytes)
{
    ALOGV("out_write: bytes: %zu", bytes);

    /* XXX: fake timing for audio output */
    struct stub_stream_out *out = (struct stub_stream_out *)stream;
    struct timespec t = { .tv_sec = 0, .tv_nsec = 0 };
    clock_gettime(CLOCK_MONOTONIC, &t);
    const int64_t now = (t.tv_sec * 1000000000LL + t.tv_nsec) / 1000;
    const int64_t elapsed_time_since_last_write = now - out->last_write_time_us;
    int64_t sleep_time = bytes * 1000000LL / audio_stream_out_frame_size(stream) /
               out_get_sample_rate(&stream->common) - elapsed_time_since_last_write;
    if (sleep_time > 0) {
        usleep(sleep_time);
    } else {
        // we don't sleep when we exit standby (this is typical for a real alsa buffer).
        sleep_time = 0;
    }
    out->last_write_time_us = now + sleep_time;
    if (out->format == AUDIO_FORMAT_PCM_16_BIT)
        pp_out_send(buffer, bytes, out->sample_rate,
                    (int)audio_channel_count_from_out_mask(out->channel_mask));
    // last_write_time_us is an approximation of when the (simulated) alsa
    // buffer is believed completely full. The usleep above waits for more space
    // in the buffer, but by the end of the sleep the buffer is considered
    // topped-off.
    //
    // On the subsequent out_write(), we measure the elapsed time spent in
    // the mixer. This is subtracted from the sleep estimate based on frames,
    // thereby accounting for drain in the alsa buffer during mixing.
    // This is a crude approximation; we don't handle underruns precisely.
    return bytes;
}

static int out_get_render_position(const struct audio_stream_out *stream,
                                   uint32_t *dsp_frames)
{
    *dsp_frames = 0;
    ALOGV("out_get_render_position: dsp_frames: %p", dsp_frames);
    return -EINVAL;
}

static int out_add_audio_effect(const struct audio_stream *stream, effect_handle_t effect)
{
    ALOGV("out_add_audio_effect: %p", effect);
    return 0;
}

static int out_remove_audio_effect(const struct audio_stream *stream, effect_handle_t effect)
{
    ALOGV("out_remove_audio_effect: %p", effect);
    return 0;
}

static int out_get_next_write_timestamp(const struct audio_stream_out *stream,
                                        int64_t *timestamp)
{
    *timestamp = 0;
    ALOGV("out_get_next_write_timestamp: %ld", (long int)(*timestamp));
    return -EINVAL;
}

/** audio_stream_in implementation **/
static uint32_t in_get_sample_rate(const struct audio_stream *stream)
{
    const struct stub_stream_in *in = (const struct stub_stream_in *)stream;

    ALOGV("in_get_sample_rate: %u", in->sample_rate);
    return in->sample_rate;
}

static int in_set_sample_rate(struct audio_stream *stream, uint32_t rate)
{
    struct stub_stream_in *in = (struct stub_stream_in *)stream;

    ALOGV("in_set_sample_rate: %u", rate);
    in->sample_rate = rate;
    return 0;
}

static size_t in_get_buffer_size(const struct audio_stream *stream)
{
    const struct stub_stream_in *in = (const struct stub_stream_in *)stream;
    size_t buffer_size = in->frame_count *
                         audio_stream_in_frame_size(&in->stream);

    ALOGV("in_get_buffer_size: %zu", buffer_size);
    return buffer_size;
}

static audio_channel_mask_t in_get_channels(const struct audio_stream *stream)
{
    const struct stub_stream_in *in = (const struct stub_stream_in *)stream;

    ALOGV("in_get_channels: %x", in->channel_mask);
    return in->channel_mask;
}

static audio_format_t in_get_format(const struct audio_stream *stream)
{
    const struct stub_stream_in *in = (const struct stub_stream_in *)stream;

    ALOGV("in_get_format: %d", in->format);
    return in->format;
}

static int in_set_format(struct audio_stream *stream, audio_format_t format)
{
    struct stub_stream_in *in = (struct stub_stream_in *)stream;

    ALOGV("in_set_format: %d", format);
    in->format = format;
    return 0;
}

static int in_standby(struct audio_stream *stream)
{
    struct stub_stream_in *in = (struct stub_stream_in *)stream;
    in->last_read_time_us = 0;
    return 0;
}

static int in_dump(const struct audio_stream *stream, int fd)
{
    dprintf(fd, "in route: 0x%x\n", atomic_load(&((const struct stub_stream_in *)stream)->route));
    return 0;
}

static int in_set_parameters(struct audio_stream *stream, const char *kvpairs)
{
    update_route(&((struct stub_stream_in *)stream)->route, kvpairs);
    return 0;
}

static char * in_get_parameters(const struct audio_stream *stream,
                                const char *keys)
{
    return route_params(atomic_load(&((const struct stub_stream_in *)stream)->route), keys);
}

static int in_set_gain(struct audio_stream_in *stream, float gain)
{
    return 0;
}

static ssize_t in_read(struct audio_stream_in *stream, void* buffer,
                       size_t bytes)
{
    ALOGV("in_read: bytes %zu", bytes);

    /* XXX: fake timing for audio input */
    struct stub_stream_in *in = (struct stub_stream_in *)stream;
    struct timespec t = { .tv_sec = 0, .tv_nsec = 0 };
    clock_gettime(CLOCK_MONOTONIC, &t);
    const int64_t now = (t.tv_sec * 1000000000LL + t.tv_nsec) / 1000;

    // we do a full sleep when exiting standby.
    const bool standby = in->last_read_time_us == 0;
    const int64_t elapsed_time_since_last_read = standby ?
            0 : now - in->last_read_time_us;
    int64_t sleep_time = bytes * 1000000LL / audio_stream_in_frame_size(stream) /
            in_get_sample_rate(&stream->common) - elapsed_time_since_last_read;
    if (sleep_time > 0) {
        usleep(sleep_time);
    } else {
        sleep_time = 0;
    }
    in->last_read_time_us = now + sleep_time;
    // last_read_time_us is an approximation of when the (simulated) alsa
    // buffer is drained by the read, and is empty.
    //
    // On the subsequent in_read(), we measure the elapsed time spent in
    // the recording thread. This is subtracted from the sleep estimate based on frames,
    // thereby accounting for fill in the alsa buffer during the interim.
    if (in->format == AUDIO_FORMAT_PCM_16_BIT)
        pp_in_fill(buffer, bytes, in->sample_rate,
                   (int)audio_channel_count_from_in_mask(in->channel_mask));
    else
        memset(buffer, 0, bytes);
    return bytes;
}

static uint32_t in_get_input_frames_lost(struct audio_stream_in *stream)
{
    return 0;
}

static int in_add_audio_effect(const struct audio_stream *stream, effect_handle_t effect)
{
    return 0;
}

static int in_remove_audio_effect(const struct audio_stream *stream, effect_handle_t effect)
{
    return 0;
}

static size_t samples_per_milliseconds(size_t milliseconds,
                                       uint32_t sample_rate,
                                       size_t channel_count)
{
    return milliseconds * sample_rate * channel_count / 1000;
}

static int adev_open_output_stream(struct audio_hw_device *dev,
                                   audio_io_handle_t handle,
                                   audio_devices_t devices,
                                   audio_output_flags_t flags,
                                   struct audio_config *config,
                                   struct audio_stream_out **stream_out,
                                   const char *address __unused)
{
    ALOGV("adev_open_output_stream...");

    *stream_out = NULL;
    struct stub_stream_out *out =
            (struct stub_stream_out *)calloc(1, sizeof(struct stub_stream_out));
    if (!out)
        return -ENOMEM;

    atomic_init(&out->route, devices);
    out->stream.common.get_sample_rate = out_get_sample_rate;
    out->stream.common.set_sample_rate = out_set_sample_rate;
    out->stream.common.get_buffer_size = out_get_buffer_size;
    out->stream.common.get_channels = out_get_channels;
    out->stream.common.get_format = out_get_format;
    out->stream.common.set_format = out_set_format;
    out->stream.common.standby = out_standby;
    out->stream.common.dump = out_dump;
    out->stream.common.set_parameters = out_set_parameters;
    out->stream.common.get_parameters = out_get_parameters;
    out->stream.common.add_audio_effect = out_add_audio_effect;
    out->stream.common.remove_audio_effect = out_remove_audio_effect;
    out->stream.get_latency = out_get_latency;
    out->stream.set_volume = out_set_volume;
    out->stream.write = out_write;
    out->stream.get_render_position = out_get_render_position;
    out->stream.get_next_write_timestamp = out_get_next_write_timestamp;
    out->sample_rate = config->sample_rate;
    if (out->sample_rate == 0)
        out->sample_rate = STUB_DEFAULT_SAMPLE_RATE;
    out->channel_mask = config->channel_mask;
    if (out->channel_mask == AUDIO_CHANNEL_NONE)
        out->channel_mask = STUB_OUTPUT_DEFAULT_CHANNEL_MASK;
    out->format = config->format;
    if (out->format == AUDIO_FORMAT_DEFAULT)
        out->format = STUB_DEFAULT_AUDIO_FORMAT;
    out->frame_count = samples_per_milliseconds(
                           STUB_OUTPUT_BUFFER_MILLISECONDS,
                           out->sample_rate, 1);

    ALOGV("adev_open_output_stream: sample_rate: %u, channels: %x, format: %d,"
          " frames: %zu", out->sample_rate, out->channel_mask, out->format,
          out->frame_count);
    *stream_out = &out->stream;
    return 0;
}

static void adev_close_output_stream(struct audio_hw_device *dev,
                                     struct audio_stream_out *stream)
{
    ALOGV("adev_close_output_stream...");
    free(stream);
}

static int adev_set_parameters(struct audio_hw_device *dev, const char *kvpairs)
{
    ALOGV("adev_set_parameters");
    return -ENOSYS;
}

static char * adev_get_parameters(const struct audio_hw_device *dev,
                                  const char *keys)
{
    ALOGV("adev_get_parameters");
    return strdup("");
}

static int adev_init_check(const struct audio_hw_device *dev)
{
    ALOGV("adev_init_check");
    return 0;
}

static int adev_set_voice_volume(struct audio_hw_device *dev, float volume)
{
    ALOGV("adev_set_voice_volume: %f", volume);
    return -ENOSYS;
}

static int adev_set_master_volume(struct audio_hw_device *dev, float volume)
{
    ALOGV("adev_set_master_volume: %f", volume);
    return -ENOSYS;
}

static int adev_get_master_volume(struct audio_hw_device *dev, float *volume)
{
    ALOGV("adev_get_master_volume: %f", *volume);
    return -ENOSYS;
}

static int adev_set_master_mute(struct audio_hw_device *dev, bool muted)
{
    ALOGV("adev_set_master_mute: %d", muted);
    return -ENOSYS;
}

static int adev_get_master_mute(struct audio_hw_device *dev, bool *muted)
{
    ALOGV("adev_get_master_mute: %d", *muted);
    return -ENOSYS;
}

static int adev_set_mode(struct audio_hw_device *dev, audio_mode_t mode)
{
    ALOGV("adev_set_mode: %d", mode);
    return 0;
}

static int adev_set_mic_mute(struct audio_hw_device *dev, bool state)
{
    ALOGV("adev_set_mic_mute: %d",state);
    return -ENOSYS;
}

static int adev_get_mic_mute(const struct audio_hw_device *dev, bool *state)
{
    ALOGV("adev_get_mic_mute");
    return -ENOSYS;
}

static size_t adev_get_input_buffer_size(const struct audio_hw_device *dev,
                                         const struct audio_config *config)
{
    size_t buffer_size = samples_per_milliseconds(
                             STUB_INPUT_BUFFER_MILLISECONDS,
                             config->sample_rate,
                             audio_channel_count_from_in_mask(
                                 config->channel_mask));

    if (!audio_has_proportional_frames(config->format)) {
        // Since the audio data is not proportional choose an arbitrary size for
        // the buffer.
        buffer_size *= 4;
    } else {
        buffer_size *= audio_bytes_per_sample(config->format);
    }
    ALOGV("adev_get_input_buffer_size: %zu", buffer_size);
    return buffer_size;
}

static int adev_open_input_stream(struct audio_hw_device *dev,
                                  audio_io_handle_t handle,
                                  audio_devices_t devices,
                                  struct audio_config *config,
                                  struct audio_stream_in **stream_in,
                                  audio_input_flags_t flags __unused,
                                  const char *address __unused,
                                  audio_source_t source __unused)
{
    ALOGV("adev_open_input_stream...");

    *stream_in = NULL;
    struct stub_stream_in *in = (struct stub_stream_in *)calloc(1, sizeof(struct stub_stream_in));
    if (!in)
        return -ENOMEM;

    atomic_init(&in->route, devices);
    in->stream.common.get_sample_rate = in_get_sample_rate;
    in->stream.common.set_sample_rate = in_set_sample_rate;
    in->stream.common.get_buffer_size = in_get_buffer_size;
    in->stream.common.get_channels = in_get_channels;
    in->stream.common.get_format = in_get_format;
    in->stream.common.set_format = in_set_format;
    in->stream.common.standby = in_standby;
    in->stream.common.dump = in_dump;
    in->stream.common.set_parameters = in_set_parameters;
    in->stream.common.get_parameters = in_get_parameters;
    in->stream.common.add_audio_effect = in_add_audio_effect;
    in->stream.common.remove_audio_effect = in_remove_audio_effect;
    in->stream.set_gain = in_set_gain;
    in->stream.get_active_microphones = active_mics;
    in->stream.read = in_read;
    in->stream.get_input_frames_lost = in_get_input_frames_lost;
    in->sample_rate = config->sample_rate;
    if (in->sample_rate == 0)
        in->sample_rate = STUB_DEFAULT_SAMPLE_RATE;
    in->channel_mask = config->channel_mask;
    if (in->channel_mask == AUDIO_CHANNEL_NONE)
        in->channel_mask = STUB_INPUT_DEFAULT_CHANNEL_MASK;
    in->format = config->format;
    if (in->format == AUDIO_FORMAT_DEFAULT)
        in->format = STUB_DEFAULT_AUDIO_FORMAT;
    in->frame_count = samples_per_milliseconds(
                          STUB_INPUT_BUFFER_MILLISECONDS, in->sample_rate, 1);

    ALOGV("adev_open_input_stream: sample_rate: %u, channels: %x, format: %d,"
          "frames: %zu", in->sample_rate, in->channel_mask, in->format,
          in->frame_count);
    *stream_in = &in->stream;
    return 0;
}

static void adev_close_input_stream(struct audio_hw_device *dev,
                                   struct audio_stream_in *in)
{
    ALOGV("adev_close_input_stream...");
    free(in);
}

static int adev_dump(const audio_hw_device_t *device, int fd)
{
    dprintf(fd, "Primary audio: %s (%s)\n", profile_name, profile_author);
    for (size_t i = 0; i < mic_count; ++i)
        dprintf(fd, "  Microphone %zu: %s [%s]\n", i, mics[i].device_id, mics[i].address);
    return 0;
}

static int adev_close(hw_device_t *device)
{
    ALOGV("adev_close");
    free(device);
    return 0;
}

static int adev_open(const hw_module_t* module, const char* name,
                     hw_device_t** device)
{
    ALOGV("adev_open: %s", name);

    struct stub_audio_device *adev;

    if (strcmp(name, AUDIO_HARDWARE_INTERFACE) != 0)
        return -EINVAL;

    adev = calloc(1, sizeof(struct stub_audio_device));
    if (!adev)
        return -ENOMEM;

    adev->device.common.tag = HARDWARE_DEVICE_TAG;
    adev->device.common.version = AUDIO_DEVICE_API_VERSION_2_0;
    adev->device.common.module = (struct hw_module_t *) module;
    adev->device.common.close = adev_close;

    adev->device.init_check = adev_init_check;
    adev->device.set_voice_volume = adev_set_voice_volume;
    adev->device.set_master_volume = adev_set_master_volume;
    adev->device.get_master_volume = adev_get_master_volume;
    adev->device.set_master_mute = adev_set_master_mute;
    adev->device.get_master_mute = adev_get_master_mute;
    adev->device.set_mode = adev_set_mode;
    adev->device.set_mic_mute = adev_set_mic_mute;
    adev->device.get_mic_mute = adev_get_mic_mute;
    adev->device.set_parameters = adev_set_parameters;
    adev->device.get_parameters = adev_get_parameters;
    adev->device.get_input_buffer_size = adev_get_input_buffer_size;
    adev->device.open_output_stream = adev_open_output_stream;
    adev->device.close_output_stream = adev_close_output_stream;
    adev->device.open_input_stream = adev_open_input_stream;
    adev->device.close_input_stream = adev_close_input_stream;
    adev->device.get_microphones = get_mics;
    adev->device.dump = adev_dump;

    *device = &adev->device.common;
    pthread_once(&pp_once, pp_start);

    return 0;
}

static struct hw_module_methods_t hal_module_methods = {
    .open = adev_open,
};

struct audio_module HAL_MODULE_INFO_SYM = {
    .common = {
        .tag = HARDWARE_MODULE_TAG,
        .module_api_version = AUDIO_MODULE_API_VERSION_0_1,
        .hal_api_version = HARDWARE_HAL_API_VERSION,
        .id = AUDIO_HARDWARE_MODULE_ID,
        .name = profile_name,
        .author = profile_author,
        .methods = &hal_module_methods,
    },
};
