#import <Foundation/Foundation.h>
#import <dlfcn.h>
#import <mach-o/dyld.h>
#import <unistd.h>

// Local, opt-in Hackintosh compatibility helper. Never accepts a target ID
// or service from arguments. Requires the private TCC manager entitlement.
int main(int argc, const char *argv[]) {
    @autoreleasepool {
        if (getuid() == 0) return 2;
        BOOL bluetooth = NO;
        if (argc == 2 && strcmp(argv[1], "--bluetooth") == 0) bluetooth = YES;
        else if (argc != 1) {
            fputs("Usage: MicrophonePermissionHelper [--bluetooth]\n", stderr);
            return 2;
        }
        uint32_t size = 0;
        _NSGetExecutablePath(NULL, &size);
        char *buffer = calloc(size, 1);
        if (!buffer || _NSGetExecutablePath(buffer, &size) != 0) return 3;
        char resolved[PATH_MAX];
        if (!realpath(buffer, resolved)) { free(buffer); return 3; }
        free(buffer);
        NSString *executable = [NSString stringWithUTF8String:resolved];
        NSString *appPath = [[[executable stringByDeletingLastPathComponent]
                              stringByDeletingLastPathComponent] stringByDeletingLastPathComponent];
        NSBundle *app = [NSBundle bundleWithPath:appPath];
        if (![app.bundleIdentifier isEqualToString:@"com.tarekwasfy.virtualaudiocables.bluetooth"]) return 4;
        void *framework = dlopen("/System/Library/PrivateFrameworks/TCC.framework/Versions/A/TCC", RTLD_LAZY);
        if (!framework) return 5;
        typedef int (*SetPermission)(CFStringRef, CFBundleRef, bool);
        SetPermission setPermission = (SetPermission)dlsym(framework, "TCCAccessSetForBundle");
        CFBundleRef bundle = CFBundleCreate(kCFAllocatorDefault, (__bridge CFURLRef)app.bundleURL);
        if (!setPermission || !bundle) { if (bundle) CFRelease(bundle); return 5; }
        CFStringRef service = bluetooth ? CFSTR("kTCCServiceBluetoothAlways") : CFSTR("kTCCServiceMicrophone");
        int result = setPermission(service, bundle, true);
        CFRelease(bundle);
        dlclose(framework);
        if (result != 0) {
            fprintf(stderr, "%s TCC request failed: %d\n", bluetooth ? "Bluetooth" : "Microphone", result);
            return 6;
        }
        fprintf(stderr, "%s TCC permission granted for this app.\n", bluetooth ? "Bluetooth" : "Microphone");
        return 0;
    }
}
