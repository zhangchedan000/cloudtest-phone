// SPDX-License-Identifier: Apache-2.0
// Q1 virtual battery. The host publishes one complete record per update.
#include <aidl/android/hardware/health/BnHealth.h>
#include <aidl/android/hardware/health/IHealthInfoCallback.h>
#include <android/binder_manager.h>
#include <android/binder_process.h>
#include <mutex>
#include <algorithm>
#include <stdio.h>
#include <unistd.h>
#include <string>
using namespace aidl::android::hardware::health;
using Status=ndk::ScopedAStatus;
using Callback=std::shared_ptr<IHealthInfoCallback>;
struct Power final : BnHealth {
    std::mutex mu;
    std::vector<Callback> listeners;
    HealthInfo data;
    std::string record;

    // A single read keeps related values consistent across each transition.
    void refresh() {
        int lv,temp,plug,design,mv,ua,health,avg=0,soh=0,cycles=0;
        FILE *fp=fopen("/vendor/etc/q1_health.conf","re");
        char line[192]={};
        if(fp){fgets(line,sizeof(line),fp);fclose(fp);}
        if(sscanf(line,"%d %d %d %d %d %d %d %d %d %d",&lv,&temp,&plug,&design,&mv,&ua,&health,&avg,&soh,&cycles)!=10 || soh<0 || soh>100 || cycles<0 || cycles>100000 ||
           lv<1||lv>100||plug<0||plug>2||design<100000||design>50000000||mv<2500||mv>5500){
            std::lock_guard<std::mutex> l(mu);
            if(!record.empty())return;
            soh=0;cycles=0;avg=-310000;lv=50;temp=310;plug=0;design=5000000;mv=3950;ua=-310000;health=2;
            snprintf(line,sizeof(line),"fallback");
        }
        {
            std::lock_guard<std::mutex> l(mu);
            if(record==line)return;
            record=line;
            auto &x=data;
            x.chargerAcOnline=plug==1;x.chargerUsbOnline=plug==2;
            x.maxChargingCurrentMicroamps=plug==1?2000000:plug==2?500000:0;
            x.maxChargingVoltageMicrovolts=plug?5000000:0;
            x.batteryStatus=plug?(lv==100?BatteryStatus::FULL:BatteryStatus::CHARGING):BatteryStatus::DISCHARGING;
            x.batteryHealth=static_cast<BatteryHealth>(health);
            x.batteryPresent=true;
            x.batteryLevel=lv;
            x.batteryVoltageMillivolts=mv;
            x.batteryTemperatureTenthsCelsius=temp;
            x.batteryCurrentMicroamps=ua;
            x.batteryCurrentAverageMicroamps=avg; x.batteryCycleCount=cycles; healthPct=soh;
            x.batteryFullChargeDesignCapacityUah=design; x.batteryFullChargeUah=soh?int64_t(design)*soh/100:design;
            x.batteryChargeCounterUah=int64_t(x.batteryFullChargeUah)*lv/100;
            x.batteryTechnology="Li-ion";
            x.batteryChargeTimeToFullNowSeconds=plug && lv==100?0:(plug && ua>0?(int64_t(x.batteryFullChargeUah)-x.batteryChargeCounterUah)*3600/ua:-1);
            x.chargingState=BatteryChargingState::NORMAL;
            x.chargingPolicy=BatteryChargingPolicy::DEFAULT;
            x.batteryCapacityLevel=lv==100?BatteryCapacityLevel::FULL:lv<=5?BatteryCapacityLevel::CRITICAL:
                lv<=15?BatteryCapacityLevel::LOW:lv>=80?BatteryCapacityLevel::HIGH:BatteryCapacityLevel::NORMAL;
        }
        notify();
    }
    HealthInfo snapshot(){std::lock_guard<std::mutex> l(mu);return data;}
    void notify(){
        std::vector<Callback> list;
        HealthInfo copy;
        {std::lock_guard<std::mutex> l(mu);list=listeners;copy=data;}
        for(const auto& c:list)if(!c->healthInfoChanged(copy).isOk())unregisterCallback(c);
    }
    Status registerCallback(const Callback& c) override{
        if(!c)return Status::fromExceptionCode(EX_ILLEGAL_ARGUMENT);
        {std::lock_guard<std::mutex> l(mu);
        bool found=false;for(auto &v:listeners)if(v->asBinder()==c->asBinder())found=true;
        if(!found)listeners.push_back(c);}
        return c->healthInfoChanged(snapshot());
    }
    Status unregisterCallback(const Callback& c) override{
        if(!c)return Status::fromExceptionCode(EX_ILLEGAL_ARGUMENT);
        std::lock_guard<std::mutex> l(mu);
        listeners.erase(std::remove_if(listeners.begin(),listeners.end(),[&](const Callback& x){return c->asBinder()==x->asBinder();}),listeners.end());
        return Status::ok();
    }
    Status update()override{refresh();notify();return Status::ok();}
    Status getHealthInfo(HealthInfo *r)override{*r=snapshot();return Status::ok();}
    Status getCapacity(int32_t *r)override{*r=snapshot().batteryLevel;return Status::ok();}
    Status getCurrentNowMicroamps(int32_t*r)override{*r=snapshot().batteryCurrentMicroamps;return Status::ok();}
    Status getCurrentAverageMicroamps(int32_t*r)override{*r=snapshot().batteryCurrentAverageMicroamps;return Status::ok();}
    Status getChargeCounterUah(int32_t*r)override{*r=snapshot().batteryChargeCounterUah;return Status::ok();}
    Status getEnergyCounterNwh(int64_t*r)override{auto s=snapshot();*r=int64_t(s.batteryChargeCounterUah)*s.batteryVoltageMillivolts;return Status::ok();}
    Status getChargeStatus(BatteryStatus*r)override{*r=snapshot().batteryStatus;return Status::ok();}
    Status getStorageInfo(std::vector<StorageInfo>*r)override{r->clear();return Status::ok();}
    Status getDiskStats(std::vector<DiskStats>*r)override{r->clear();return Status::ok();}
    Status getHingeInfo(std::vector<HingeInfo>*r)override{r->clear();return Status::ok();}
    Status getChargingPolicy(BatteryChargingPolicy*r)override{*r=BatteryChargingPolicy::DEFAULT;return Status::ok();}
    Status setChargingPolicy(BatteryChargingPolicy)override{return Status::fromExceptionCode(EX_UNSUPPORTED_OPERATION);}
    int healthPct=0;
    Status getBatteryHealthData(BatteryHealthData*r)override{
        std::lock_guard<std::mutex> l(mu);
        if(!healthPct)return Status::fromExceptionCode(EX_UNSUPPORTED_OPERATION);
        r->batteryStateOfHealth=healthPct;return Status::ok();
    }
};
int main(){
    auto service=ndk::SharedRefBase::make<Power>();
    service->refresh();
    ABinderProcess_setThreadPoolMaxThreadCount(3);
    ABinderProcess_startThreadPool();
    auto binder=service->asBinder();
    if(AServiceManager_addService(binder.get(),"android.hardware.health.IHealth/default")!=EX_NONE)return 2;
    for(;;){sleep(1);service->refresh();}
}
