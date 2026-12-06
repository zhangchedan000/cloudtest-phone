/*
 * prism-phone 本地垫片：AOSP 的 binder_manager.h 会 #include <android/llndk-versioning.h>，
 * 这个头文件是平台（LLNDK）专用、NDK sysroot 里没有。我们只用到里面的 __INTRODUCED_IN_LLNDK 宏，
 * 它只是给符号标 API 级别（对我们手写的客户端无影响），这里定义成空即可。
 */
#pragma once
#ifndef __INTRODUCED_IN_LLNDK
#define __INTRODUCED_IN_LLNDK(vendor_api_level)
#endif
