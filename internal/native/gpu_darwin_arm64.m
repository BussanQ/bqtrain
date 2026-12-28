//go:build cgo

#import <IOKit/IOKitLib.h>
#import <Metal/Metal.h>

static double counter(CFDictionaryRef stats, CFStringRef key) {
    CFTypeRef value = CFDictionaryGetValue(stats, key);
    double n;
    if (!value || CFGetTypeID(value) != CFNumberGetTypeID() ||
        !CFNumberGetValue(value, kCFNumberDoubleType, &n)) return -1;
    return n;
}

// One snapshot for the whole device. MTLDevice.currentAllocatedSize would
// measure only resources allocated through this process's Metal device.
void BQReadAppleGPU(double *util, double *used, double *allocated, double *budget) {
    @autoreleasepool {
        id<MTLDevice> gpu = MTLCreateSystemDefaultDevice();
        if (!gpu) return;
        *budget = gpu.recommendedMaxWorkingSetSize;
        io_service_t service = IOServiceGetMatchingService(MACH_PORT_NULL,
                                                          IORegistryEntryIDMatching(gpu.registryID));
        [gpu release];
        if (!service) return;
        CFTypeRef stats = IORegistryEntryCreateCFProperty(service, CFSTR("PerformanceStatistics"),
                                                         kCFAllocatorDefault, 0);
        IOObjectRelease(service);
        if (!stats) return;
        if (CFGetTypeID(stats) == CFDictionaryGetTypeID()) {
            *util = counter(stats, CFSTR("Device Utilization %"));
            *used = counter(stats, CFSTR("In use system memory"));
            *allocated = counter(stats, CFSTR("Alloc system memory"));
        }
        CFRelease(stats);
    }
}
