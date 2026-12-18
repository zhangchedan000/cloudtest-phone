// SPDX-License-Identifier: Apache-2.0
// Q1 virtual motion sensor for reproducible Android app tests.
// Counter starts at zero on a new instance boot. No unsolicited motion.
#include "V2_1/SubHal.h"
#include <mutex>
#include <errno.h>
extern "C" int __android_log_print(int,const char*,const char*,...);
#include <pthread.h>
#include <stdio.h>
#include <time.h>
#include <unistd.h>
namespace {
using namespace android;
using namespace android::hardware;
namespace s=android::hardware::sensors;
using namespace s::V2_1;
using namespace s::V2_1::implementation;
using s::V1_0::Result;
using s::V1_0::OperationMode;
using s::V1_0::SharedMemInfo;
using s::V1_0::RateLevel;
class Steps final:public ISensorsSubHal {
    std::mutex mu;
    sp<IHalProxyCallback> cb;
    // The host owns the test scenario. HAL only delivers subscribed events.
    struct Channel {
        int type=0, flags=0;
        bool active=false;
        long long seen=0;
        int handle() const {return type+((flags&1)?100:0);}
        bool trigger() const {return (flags&6)==4;}
    } channels[16];
    int count=0;
    float maxAngle=180;
    bool started=false,steps=false;
    uint64_t delivered=0;
    struct State {
        long long significant=0,tilt=0,pickup=0,motion=0,orientation=0,stationary=0;
        double x=0,y=0,z=0,angle=0;
        long long value(int t) const {
            switch(t){
                case 17:return significant;
                case 22:return tilt;
                case 25:return pickup;
                case 27:return orientation;
                case 29:return stationary;
                case 30:return motion;
                case 36:return static_cast<long long>(angle*100000+0.5);
                default:return 0;
            }
        }
    };
    static const char* label(int t){
        switch(t){
            case 17:return "significant_motion";
            case 18:return "step_detector";
            case 19:return "step_counter";
            case 22:return "tilt_detector";
            case 25:return "pick_up_gesture";
            case 27:return "device_orientation";
            case 29:return "stationary_detect";
            case 30:return "motion_detect";
            case 36:return "hinge_angle";
            default:return nullptr;
        }
    }
    Channel* channel(int h){
        for(int i=0;i<count;++i) if(channels[i].handle()==h) return channels+i;
        return nullptr;
    }
    static bool readState(State &s){
        FILE* f=fopen("/vendor/etc/sensors/q1_state","re");
        if(!f)return false;
        double impulse; long long epoch;
        int n=fscanf(f,"%lld%lld%lld%lld%lld%lf%lf%lf%lf%lf%lld%lld",&s.significant,&s.tilt,&s.pickup,&s.motion,&s.orientation,&s.x,&s.y,&s.z,&s.angle,&impulse,&epoch,&s.stationary);
        fclose(f);return n==12;
    }
    static uint64_t target(){
        unsigned long long n=0;
        FILE* f=fopen("/vendor/etc/sensors/q1_steps","re");
        if(f){if(fscanf(f,"%llu",&n)!=1)n=0; fclose(f);}
        return n;
    }
    void publish(Channel& c,bool flush=false){
        Event e{};
        timespec ts{};
        clock_gettime(CLOCK_BOOTTIME,&ts);
        e.timestamp=1000000000LL*ts.tv_sec+ts.tv_nsec;
        e.sensorHandle=c.handle();
        if(flush){
            e.sensorType=SensorType::META_DATA;
            e.u.meta.what=s::V1_0::MetaDataEventType::META_DATA_FLUSH_COMPLETE;
        }else{
            e.sensorType=static_cast<SensorType>(c.type);
            if(c.type==19)e.u.stepCount=delivered;
            else if(c.type==36)e.u.scalar=static_cast<float>(c.seen/100000.0);
            else e.u.scalar=(c.type==27)?float(c.seen):1.0f;
            if(c.trigger()) c.active=false;
        }
        cb->postEvents({e},cb->createScopedWakelock((c.flags&1)!=0));
    }
    void pollOnce(int tick){
        std::lock_guard<std::mutex> l(mu);
        if(!cb)return;
        bool step=steps && tick==0 && delivered<target();
        if(step)++delivered;
        State state;
        bool loaded=false;
        for(int i=0;i<count;++i){
            auto& c=channels[i];
            if(!c.active)continue;
            if(c.type==18||c.type==19){if(step)publish(c);continue;}
            if(!loaded){if(!readState(state))break;loaded=true;}
            long long next=state.value(c.type);
            if(next==c.seen)continue;
            c.seen=next;
            publish(c);
        }
    }
    static void* loop(void* data){
        auto self=static_cast<Steps*>(data);
        for(int tick=0;;tick=(tick+1)%5){
            usleep(50000);
            self->pollOnce(tick);
        }
    }
public:
    Steps(){
        FILE *f=fopen("/vendor/etc/sensors/q1_channels","re");
        if(!f){__android_log_print(6,"Q1Motion","Channel configuration unavailable (%d)",errno);return;}
        int t,flags;
        if(fscanf(f,"%f",&maxAngle)!=1){fclose(f);return;}
        while(count<16 && fscanf(f,"%d %d",&t,&flags)==2){
            if(!label(t)||flags<0||flags>7)continue;
            Channel c{t,flags};
            if(channel(c.handle()))continue;
            channels[count++]=c;
            if(t==19)steps=true;
        }
        fclose(f);
        __android_log_print(4,"Q1Motion","Loaded %d virtual test channels",count);
    }
    const std::string getName() override{return "Q1 virtual test sensors";}
    Return<void> getSensorsList_2_1(getSensorsList_2_1_cb fn) override {
        hidl_vec<SensorInfo> list;list.resize(count);
        for(int i=0;i<count;i++){
            auto& c=channels[i];
            auto& s=list[i];
            s.sensorHandle=c.handle();
            char name[96],type[96];
            snprintf(name,sizeof(name),"Q1 Virtual %s%s",label(c.type),(c.flags&1)?" Wakeup":"");
            snprintf(type,sizeof(type),"android.sensor.%s",label(c.type));
            s.name=name;s.typeAsString=type;
            s.vendor="Q1 Test Lab";s.version=1;
            s.type=static_cast<SensorType>(c.type);
            if(c.type==18||c.type==19)s.requiredPermission="android.permission.ACTIVITY_RECOGNITION";
            s.maxRange=c.type==19?16777216:(c.type==27?3:1);
            if(c.type==36)s.maxRange=maxAngle;
            s.resolution=c.type==36?0.01f:1;s.power=0;s.minDelay=c.trigger()?-1:0;
            s.flags=c.flags;
        }
        fn(list);return Void();
    }
    Return<Result> initialize(const sp<IHalProxyCallback>& proxy) override{
        std::lock_guard<std::mutex> l(mu);
        cb=proxy;
        for(auto& c:channels)c.active=false;
        if(!started){
            if(steps)delivered=target();
            pthread_t thread;
            if(pthread_create(&thread,nullptr,loop,this))return Result::INVALID_OPERATION;
            pthread_detach(thread);started=true;
        }
        return Result::OK;
    }
    Return<Result> activate(int32_t h,bool enabled) override{
        std::lock_guard<std::mutex> l(mu);
        Channel* c=channel(h);
        if(!c)return Result::BAD_VALUE;
        if(enabled&&!c->active){
            State state;
            if(!readState(state))return Result::INVALID_OPERATION;
            c->seen=state.value(c->type);
            c->active=true;
            if(cb&&(c->type==19||c->type==27||c->type==36))publish(*c);
        }
        c->active=enabled;
        return Result::OK;
    }
    Return<Result> batch(int32_t h,int64_t,int64_t) override{return channel(h)?Result::OK:Result::BAD_VALUE;}
    Return<Result> flush(int32_t h) override{
        std::lock_guard<std::mutex> l(mu);
        auto c=channel(h);
        if(!cb||!c||!c->active||c->trigger())return Result::BAD_VALUE;
        publish(*c,true);return Result::OK;
    }
    Return<Result> setOperationMode(OperationMode mode) override{return mode==OperationMode::NORMAL?Result::OK:Result::INVALID_OPERATION;}
    Return<Result> injectSensorData_2_1(const Event&) override{return Result::INVALID_OPERATION;}
    Return<void> registerDirectChannel(const SharedMemInfo&,registerDirectChannel_cb f) override{f(Result::INVALID_OPERATION,0);return Void();}
    Return<Result> unregisterDirectChannel(int32_t) override{return Result::INVALID_OPERATION;}
    Return<void> configDirectReport(int32_t,int32_t,RateLevel,configDirectReport_cb f) override{f(Result::INVALID_OPERATION,0);return Void();}
    Return<void> debug(const hidl_handle&,const hidl_vec<hidl_string>&) override{return Void();}
};
}
extern "C" __attribute__((visibility("default"))) ISensorsSubHal* sensorsHalGetSubHal_2_1(uint32_t* version){
    *version=SUB_HAL_2_1_VERSION;
    static auto impl=new Steps();
    return impl;
}
