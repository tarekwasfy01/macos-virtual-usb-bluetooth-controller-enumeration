#import <Foundation/Foundation.h>
#import <IOBluetooth/IOBluetooth.h>
#import <CoreAudio/CoreAudio.h>
#import <unistd.h>

static BOOL unityCableVolume = NO;
static BOOL verifyOnly = NO;

@interface BluetoothConnectRunner : NSObject
@property(nonatomic, strong) IOBluetoothDevice *device;
@property(nonatomic, strong) NSTimer *timeoutTimer;
@property(nonatomic, strong) NSTimer *retryTimer;
@property(nonatomic, strong) NSTimer *pairTimer;
@property(nonatomic, strong) IOBluetoothDevicePair *pair;
@property(nonatomic) int openAttempts;
@property(nonatomic) BOOL pairVirtual;
@property(nonatomic) BOOL pairAfterConnect;
@property(nonatomic) BOOL pairingAttempted;
@property(nonatomic) int sdpAttempts;
@property(nonatomic) BOOL pairingForSDP;
@property(nonatomic) BOOL connectOnly;
@property(nonatomic) BOOL disconnectAfter;
@property(nonatomic) BOOL holdConnection;
@property(nonatomic) BOOL allowOutputPending;
@property(nonatomic) BOOL connectedBefore;
@property(nonatomic, copy) NSString *selectOutputName;
@property(nonatomic, copy) NSString *selectInputName;
@property(nonatomic) int exitCode;
@property(nonatomic) BOOL finished;
- (void)start;
- (void)connectionComplete:(IOBluetoothDevice *)device status:(IOReturn)status;
- (void)sdpQueryComplete:(IOBluetoothDevice *)device status:(IOReturn)status;
@end

static void printUsage(void) {
    fprintf(stderr,
        "Usage: Bluetooth-Connect [--list] [--list-outputs|--list-inputs] [--connect-only] [--select-output NAME] [--select-input NAME] [--allow-output-pending] [--disconnect-after] [BD_ADDR]\n"
        "Default address: 02:00:00:CA:00:21\n"
        "Default action: open the baseband connection, then query all SDP services.\n");
}

static NSArray<NSDictionary *> *coreAudioDevices(AudioObjectPropertyScope scope) {
    AudioObjectPropertyAddress devicesAddress = { kAudioHardwarePropertyDevices, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain };
    UInt32 size = 0;
    if (AudioObjectGetPropertyDataSize(kAudioObjectSystemObject, &devicesAddress, 0, NULL, &size) != noErr || size == 0) return @[];
    AudioDeviceID *ids = calloc(1, size);
    if (!ids) return @[];
    if (AudioObjectGetPropertyData(kAudioObjectSystemObject, &devicesAddress, 0, NULL, &size, ids) != noErr) { free(ids); return @[]; }
    NSMutableArray *outputs = [NSMutableArray array];
    for (UInt32 i = 0; i < size / sizeof(AudioDeviceID); i++) {
        AudioObjectPropertyAddress streamsAddress = { kAudioDevicePropertyStreamConfiguration, scope, kAudioObjectPropertyElementMain };
        UInt32 streamSize = 0;
        if (AudioObjectGetPropertyDataSize(ids[i], &streamsAddress, 0, NULL, &streamSize) != noErr || streamSize < sizeof(AudioBufferList)) continue;
        AudioBufferList *buffers = calloc(1, streamSize);
        if (!buffers) continue;
        UInt32 actualSize = streamSize;
        OSStatus status = AudioObjectGetPropertyData(ids[i], &streamsAddress, 0, NULL, &actualSize, buffers);
        UInt32 channels = 0;
        if (status == noErr) for (UInt32 b = 0; b < buffers->mNumberBuffers; b++) channels += buffers->mBuffers[b].mNumberChannels;
        free(buffers);
        if (status != noErr || channels == 0) continue;
        AudioObjectPropertyAddress nameAddress = { kAudioObjectPropertyName, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain };
        CFStringRef cfName = NULL; UInt32 nameSize = sizeof(cfName);
        if (AudioObjectGetPropertyData(ids[i], &nameAddress, 0, NULL, &nameSize, &cfName) != noErr || !cfName) continue;
        NSString *name = CFBridgingRelease(cfName);
        AudioObjectPropertyAddress uidAddress = { kAudioDevicePropertyDeviceUID, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain };
        CFStringRef cfUID = NULL; UInt32 uidSize = sizeof(cfUID);
        NSString *uid = @"(no UID)";
        if (AudioObjectGetPropertyData(ids[i], &uidAddress, 0, NULL, &uidSize, &cfUID) == noErr && cfUID) uid = CFBridgingRelease(cfUID);
        [outputs addObject:@{ @"id": @(ids[i]), @"name": name, @"uid": uid }];
    }
    free(ids);
    return outputs;
}

static NSArray<NSDictionary *> *coreAudioOutputs(void) { return coreAudioDevices(kAudioDevicePropertyScopeOutput); }
static NSArray<NSDictionary *> *coreAudioInputs(void) { return coreAudioDevices(kAudioDevicePropertyScopeInput); }

static void listCoreAudioDevices(NSArray<NSDictionary *> *devices, const char *direction) {
    if (devices.count == 0) {
        printf("No CoreAudio %s devices were enumerated.\n", direction);
        return;
    }
    for (NSDictionary *item in devices) printf("%s\t%s\n", [item[@"name"] UTF8String], [item[@"uid"] UTF8String]);
}

static BOOL coreAudioNameMatches(NSString *actual, NSString *wanted) {
    if ([actual caseInsensitiveCompare:wanted] == NSOrderedSame) return YES;
    NSString *spaceSuffix = [wanted stringByAppendingString:@" "];
    NSString *parenSuffix = [wanted stringByAppendingString:@" ("];
    return [actual rangeOfString:spaceSuffix options:NSCaseInsensitiveSearch].location == 0 ||
           [actual rangeOfString:parenSuffix options:NSCaseInsensitiveSearch].location == 0;
}

static BOOL setCoreAudioDefaultRoute(NSDictionary *item, BOOL output, const char *matchedBy) {
    if (verifyOnly) {
        printf("COREAUDIO available direction=%s name=%s uid=%s matched_by=%s\n",
               output ? "output" : "input", [item[@"name"] UTF8String] ?: "(unnamed)",
               [item[@"uid"] UTF8String] ?: "(no UID)", matchedBy);
        return YES;
    }
    AudioDeviceID deviceID = [item[@"id"] unsignedIntValue];
    AudioObjectPropertyAddress address = { output ? kAudioHardwarePropertyDefaultOutputDevice : kAudioHardwarePropertyDefaultInputDevice, kAudioObjectPropertyScopeGlobal, kAudioObjectPropertyElementMain };
    OSStatus status = AudioObjectSetPropertyData(kAudioObjectSystemObject, &address, 0, NULL, sizeof(deviceID), &deviceID);
    if (status != noErr) fprintf(stderr, "CoreAudio route selection failed: OSStatus=%d\n", (int)status);
    if (status == noErr) {
        printf("COREAUDIO route direction=%s actual_name=%s uid=%s matched_by=%s\n",
               output ? "output" : "input", [item[@"name"] UTF8String] ?: "(unnamed)",
               [item[@"uid"] UTF8String] ?: "(no UID)", matchedBy);
    }
    return status == noErr;
}

static BOOL selectCoreAudioRoute(NSString *wanted, NSString *peerAddress, BOOL output) {
    NSString *addressToken = [[peerAddress stringByReplacingOccurrencesOfString:@":" withString:@"-"] lowercaseString];
    NSArray<NSDictionary *> *devices = output ? coreAudioOutputs() : coreAudioInputs();

    // Prefer a stable per-device UID over a display name. macOS can keep a
    // stale peer name cached, and multiple Cable peers may have similar names.
    if (addressToken.length > 0) {
        for (NSDictionary *item in devices) {
            NSString *uid = item[@"uid"] ?: @"";
            if ([uid rangeOfString:addressToken options:NSCaseInsensitiveSearch].location != NSNotFound) {
                BOOL selected = setCoreAudioDefaultRoute(item, output, "peer-address");
                if (selected && output && unityCableVolume && [wanted hasPrefix:@"Cable "]) {
                    AudioDeviceID device = [item[@"id"] unsignedIntValue];
                    Float32 volume = 1.0f;
                    for (AudioObjectPropertyElement channel = 0; channel <= 2; channel++) {
                        AudioObjectPropertyAddress property = { kAudioDevicePropertyVolumeScalar, kAudioDevicePropertyScopeOutput, channel };
                        Boolean settable = false;
                        if (!AudioObjectHasProperty(device, &property) ||
                            AudioObjectIsPropertySettable(device, &property, &settable) != noErr || !settable) continue;
                        OSStatus status = AudioObjectSetPropertyData(device, &property, 0, NULL, sizeof(volume), &volume);
                        printf("COREAUDIO cable output volume channel=%u scalar=1 status=%d\n", channel, (int)status);
                    }
                }
                return selected;
            }
        }
    }

    // A cached display name can belong to a different Bluetooth peer.
    if (verifyOnly) return NO;

    NSMutableArray<NSDictionary *> *nameMatches = [NSMutableArray array];
    for (NSDictionary *item in devices) {
        if (coreAudioNameMatches(item[@"name"] ?: @"", wanted)) [nameMatches addObject:item];
    }
    if (nameMatches.count == 1) return setCoreAudioDefaultRoute(nameMatches.firstObject, output, "unique-name-fallback");
    if (nameMatches.count > 1) {
        fprintf(stderr, "CoreAudio %s route name %s is ambiguous (%lu matches); refusing to select a stale Cable route.\n",
                output ? "output" : "input", wanted.UTF8String, (unsigned long)nameMatches.count);
        listCoreAudioDevices(nameMatches, output ? "matching output" : "matching input");
    }
    return NO;
}

static BOOL selectCoreAudioOutput(NSString *wanted, NSString *peerAddress) { return selectCoreAudioRoute(wanted, peerAddress, YES); }
static BOOL selectCoreAudioInput(NSString *wanted, NSString *peerAddress) { return selectCoreAudioRoute(wanted, peerAddress, NO); }

static void listPairedDevices(void) {
    NSArray<IOBluetoothDevice *> *devices = [IOBluetoothDevice pairedDevices];
    if (devices.count == 0) {
        puts("No paired Bluetooth devices returned by IOBluetooth.");
        return;
    }
    for (IOBluetoothDevice *device in devices) {
        NSString *name = device.name ?: @"(unnamed)";
        printf("%s\t%s\t%s\n", device.addressString.UTF8String ?: "?",
               name.UTF8String ?: "(unnamed)", device.isConnected ? "connected" : "disconnected");
    }
}

@implementation BluetoothConnectRunner

- (void)finish:(int)code {
    if (self.finished) return;
    if (code == 0 && self.holdConnection) {
        self.exitCode = 0;
        [self.timeoutTimer invalidate];
        self.timeoutTimer = nil;
        [self.retryTimer invalidate];
        self.retryTimer = nil;
        [self.pairTimer invalidate];
        self.pairTimer = nil;
        puts("CONNECTION held open=yes; waiting for the app to release this Bluetooth peer.");
        fflush(stdout);
        return;
    }
    self.finished = YES;
    self.exitCode = code;
    [self.timeoutTimer invalidate];
    self.timeoutTimer = nil;
    [self.retryTimer invalidate];
    self.retryTimer = nil;
    [self.pairTimer invalidate];
    self.pairTimer = nil;
    if (self.pair) {
        self.pair.delegate = nil;
        [self.pair stop];
        self.pair = nil;
    }
    CFRunLoopStop(CFRunLoopGetMain());
}

- (void)startSDP {
    printf("BASEBAND connected=%s address=%s name=%s\n",
           self.device.isConnected ? "yes" : "no",
           self.device.addressString.UTF8String ?: "?",
           self.device.name.UTF8String ?: "(unnamed)");
    if (self.connectOnly) {
        puts("RESULT baseband connection established; SDP query skipped by --connect-only.");
        [self finish:0];
        return;
    }
    self.sdpAttempts++;
    BOOL targeted = self.pairAfterConnect && self.sdpAttempts >= 3 &&
                    (self.selectInputName.length || self.selectOutputName.length);
    IOReturn result;
    if (targeted) {
        UInt16 uuid = self.selectInputName.length ? 0x111E : 0x110B;
        printf("SDP starting targeted service query UUID=0x%04X...\n", uuid);
        result = [self.device performSDPQuery:self uuids:@[[IOBluetoothSDPUUID uuid16:uuid]]];
    } else {
        puts("SDP starting full service query (L2CAP-derived records)...");
        result = [self.device performSDPQuery:self];
    }
    if (result != kIOReturnSuccess) {
        fprintf(stderr, "SDP could not start: IOReturn=0x%08X\n", (unsigned int)result);
        [self finish:1];
    }
}

- (void)retrySDP:(NSTimer *)timer {
    (void)timer;
    if (!self.finished) [self startSDP];
}

- (void)retryServiceDiscovery {
    printf("SDP not ready; retrying query %d/5.\n", self.sdpAttempts + 1);
    self.retryTimer = [NSTimer scheduledTimerWithTimeInterval:1.0 target:self
        selector:@selector(retrySDP:) userInfo:nil repeats:NO];
}

- (void)pairTimedOut:(NSTimer *)timer {
    (void)timer;
    if (self.finished || !self.pairingForSDP) return;
    puts("PAIR did not complete; checking cable services again.");
    self.pair.delegate = nil;
    [self.pair stop];
    self.pair = nil;
    self.pairingForSDP = NO;
    [self startSDP];
}

- (void)beginVirtualPairing {
    NSString *addr = [[(self.device.addressString ?: @"") lowercaseString] stringByReplacingOccurrencesOfString:@":" withString:@"-"];
    if (![addr hasPrefix:@"02-00-00-ca-11-"]) {
        fprintf(stderr, "Refusing automatic pairing for a non-cable address.\n");
        [self finish:1]; return;
    }
    self.pairingAttempted = YES;
    self.pair = [IOBluetoothDevicePair pairWithDevice:self.device];
    self.pair.delegate = self;
    IOReturn status = [self.pair start];
    printf("PAIR virtual cable start status=0x%08X\n", (unsigned int)status);
    if (status != kIOReturnSuccess) {
        if (self.pairingForSDP) { self.pairingForSDP = NO; [self startSDP]; }
        else [self finish:1];
    } else if (self.pairingForSDP) {
        // IOBluetooth callbacks can arrive in a run-loop mode that does not
        // service a default-mode timer. Schedule the watchdog on the main queue.
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
            if (self.pairingForSDP) [self pairTimedOut:nil];
        });
    }
}

- (void)tryOpenConnection {
    if (self.finished) return;
    if (self.device.isConnected) {
        puts("BASEBAND already connected.");
        // A live cable link can already expose its services before IOBluetooth
        // updates isPaired. Starting another pairing here can wait forever.
        // Query the live services first; pair only if service discovery fails.
        [self startSDP];
        return;
    }
    self.openAttempts++;
    printf("BASEBAND opening connection to %s...\n", self.device.addressString.UTF8String ?: "?");
    // Bound each page attempt so a missing peer cannot consume the entire
    // cable connection window. The timeout unit is 0.625 ms.
    IOReturn result = [self.device openConnection:self withPageTimeout:0x0800 authenticationRequired:NO];
    if (result != kIOReturnSuccess) {
        fprintf(stderr, "openConnection could not start: IOReturn=0x%08X\n", (unsigned int)result);
        // A newly enumerated virtual peer may not yet be paired. Try the
        // existing restricted virtual-pairing path once before retrying paging.
        if (self.pairAfterConnect && !self.device.isPaired && !self.pairingAttempted) {
            puts("BASEBAND could not start on unpaired virtual cable; attempting pairing once.");
            self.pairingForSDP = NO;
            [self beginVirtualPairing];
            return;
        }
        if (self.openAttempts < 8) {
            printf("BASEBAND retry %d/8 after selection settles.\n", self.openAttempts + 1);
            self.retryTimer = [NSTimer scheduledTimerWithTimeInterval:1.0 target:self
                selector:@selector(retryOpen:) userInfo:nil repeats:NO];
        } else {
            [self finish:1];
        }
        return;
    }
    // IOBluetoothDevice reports the eventual asynchronous result through
    // connectionComplete:status:; the run loop stays active until that callback.
}

- (void)retryOpen:(NSTimer *)timer {
    (void)timer;
    [self tryOpenConnection];
}

- (void)start {
    self.timeoutTimer = [NSTimer scheduledTimerWithTimeInterval:30.0
        target:self selector:@selector(timedOut:) userInfo:nil repeats:NO];
    self.connectedBefore = self.device.isConnected;
    if (self.pairVirtual && !self.pairAfterConnect && !self.device.isPaired) {
        [self beginVirtualPairing]; return;
    }
    [self tryOpenConnection];
}

- (void)devicePairingUserConfirmationRequest:(id)sender numericValue:(BluetoothNumericValue)value {
    // The local cable emulator uses zero for SSP numeric comparison.
    // Never approve a different number or a non-cable device.
    BOOL accept = self.pairVirtual && value == 0;
    printf("PAIR numeric=%u accepted=%s\n", (unsigned)value, accept ? "yes" : "no");
    [sender replyUserConfirmation:accept];
}

- (void)devicePairingFinished:(id)sender error:(IOReturn)error {
    (void)sender;
    printf("PAIR finished status=0x%08X\n", (unsigned int)error);
    self.pair.delegate = nil;
    self.pair = nil;
    [self.pairTimer invalidate];
    self.pairTimer = nil;
    if (self.pairingForSDP) {
        self.pairingForSDP = NO;
        [self startSDP]; return;
    }
    if (error != kIOReturnSuccess) { [self finish:1]; return; }
    [self tryOpenConnection];
}

- (void)connectionComplete:(IOBluetoothDevice *)device status:(IOReturn)status {
    (void)device;
    printf("BASEBAND callback status=0x%08X\n", (unsigned int)status);
    if (status != kIOReturnSuccess && !self.device.isConnected) {
        if (self.openAttempts < 8) {
            printf("BASEBAND retry %d/8 after failed page.\n", self.openAttempts + 1);
            self.retryTimer = [NSTimer scheduledTimerWithTimeInterval:1.0 target:self
                selector:@selector(retryOpen:) userInfo:nil repeats:NO];
            return;
        }
        fprintf(stderr, "Bluetooth baseband connection failed. Check that the peer is visible and paired if required.\n");
        [self finish:1];
        return;
    }
    [self tryOpenConnection];
}

- (void)sdpQueryComplete:(IOBluetoothDevice *)device status:(IOReturn)status {
    (void)device;
    printf("SDP callback status=0x%08X\n", (unsigned int)status);
    if (status != kIOReturnSuccess) {
        if (self.pairAfterConnect && self.sdpAttempts < 5 && self.device.isConnected) {
            [self retryServiceDiscovery]; return;
        }
        if (self.pairAfterConnect && !self.device.isPaired && !self.pairingAttempted) {
            puts("SDP failed on connected cable; attempting pairing once.");
            self.pairingForSDP = YES;
            [self beginVirtualPairing]; return;
        }
        fprintf(stderr, "SDP query failed; inspect emulator L2CAP/SDP logs.\n");
        [self finish:1];
        return;
    }

    NSArray<IOBluetoothSDPServiceRecord *> *services = self.device.services ?: @[];
    printf("SDP service_count=%lu\n", (unsigned long)services.count);
    BOOL foundA2DP = NO, foundHFP = NO;
    for (IOBluetoothSDPServiceRecord *service in services) {
        NSString *name = [service getServiceName] ?: @"(unnamed service)";
        BOOL a2dp = [service matchesUUID16:0x110B];
        BOOL hfpHF = [service matchesUUID16:0x111E];
        BOOL hfpAG = [service matchesUUID16:0x111F];
        BluetoothL2CAPPSM psm = 0;
        BluetoothRFCOMMChannelID rfcomm = 0;
        BOOL hasPSM = [service getL2CAPPSM:&psm] == kIOReturnSuccess;
        BOOL hasRFCOMM = [service getRFCOMMChannelID:&rfcomm] == kIOReturnSuccess;
        printf("SERVICE name=%s a2dp_sink=%s hfp_hf=%s hfp_ag=%s",
               name.UTF8String ?: "(unnamed)", a2dp ? "yes" : "no",
               hfpHF ? "yes" : "no", hfpAG ? "yes" : "no");
        if (hasPSM) printf(" psm=0x%04X", psm);
        if (hasRFCOMM) printf(" rfcomm=%u", rfcomm);
        putchar('\n');
        foundA2DP |= a2dp;
        foundHFP |= hfpHF || hfpAG;
    }
    printf("RESULT sdp_ok=yes a2dp_sink=%s hfp_record=%s\n",
           foundA2DP ? "yes" : "no", foundHFP ? "yes" : "no");
    BOOL missingRequestedService = (self.selectOutputName.length && !foundA2DP) ||
                                   (self.selectInputName.length && !foundHFP);
    if (self.pairAfterConnect && missingRequestedService && self.sdpAttempts < 5) {
        [self retryServiceDiscovery]; return;
    }
    if (self.pairAfterConnect && !self.device.isPaired && !self.pairingAttempted && missingRequestedService) {
        puts("Requested cable service missing; attempting pairing once.");
        self.pairingForSDP = YES;
        [self beginVirtualPairing]; return;
    }
    if (self.selectOutputName.length > 0) {
        if (!foundA2DP) {
            fprintf(stderr, "No A2DP Sink service (0x110B) in SDP; refusing to change the CoreAudio output.\n");
            [self finish:3];
            return;
        }
        puts("COREAUDIO waiting up to 15 seconds for the named output...");
        for (int attempt = 0; attempt < 30; attempt++) {
            if (selectCoreAudioOutput(self.selectOutputName, self.device.addressString)) {
                printf("COREAUDIO selected output accessory=%s peer=%s\n", self.selectOutputName.UTF8String,
                       self.device.addressString.UTF8String ?: "?");
                break;
            }
            usleep(500000);
        }
        if (!selectCoreAudioOutput(self.selectOutputName, self.device.addressString)) {
            fprintf(stderr, "A2DP SDP succeeded, but CoreAudio output %s is not currently enumerable.\n", self.selectOutputName.UTF8String);
            puts("COREAUDIO available outputs (name<TAB>UID):");
            listCoreAudioDevices(coreAudioOutputs(), "output");
            if (self.allowOutputPending) {
                printf("COREAUDIO pending=yes name=%s; Bluetooth baseband and SDP succeeded, connection remains open.\n", self.selectOutputName.UTF8String);
                [self finish:0];
            } else {
                [self finish:4];
            }
            return;
        }
    }
    if (self.selectInputName.length > 0) {
        if (!foundHFP) {
            fprintf(stderr, "No HFP Hands-Free service (0x111E) in SDP; refusing to change the CoreAudio input.\n");
            [self finish:3];
            return;
        }
        puts("COREAUDIO waiting up to 15 seconds for the named input...");
        BOOL selected = NO;
        for (int attempt = 0; attempt < 30; attempt++) {
            if (selectCoreAudioInput(self.selectInputName, self.device.addressString)) { selected = YES; break; }
            usleep(500000);
        }
        if (!selected) {
            fprintf(stderr, "HFP SDP succeeded, but CoreAudio input %s is not currently enumerable.\n", self.selectInputName.UTF8String);
            puts("COREAUDIO available inputs (name<TAB>UID):");
            listCoreAudioDevices(coreAudioInputs(), "input");
            if (self.allowOutputPending) {
                printf("COREAUDIO pending=yes input=%s; Bluetooth baseband and SDP succeeded, connection remains open.\n", self.selectInputName.UTF8String);
                [self finish:0];
            } else {
                [self finish:4];
            }
            return;
        }
        printf("COREAUDIO selected input accessory=%s peer=%s\n", self.selectInputName.UTF8String,
               self.device.addressString.UTF8String ?: "?");
    }
    if (self.disconnectAfter && !self.connectedBefore && self.device.isConnected) {
        IOReturn closeResult = [self.device closeConnection];
        printf("DISCONNECT status=0x%08X\n", (unsigned int)closeResult);
    }
    [self finish:0];
}

- (void)timedOut:(NSTimer *)timer {
    (void)timer;
    fprintf(stderr, "Bluetooth operation timed out after 30 seconds.\n");
    [self finish:2];
}

@end

int main(int argc, const char *argv[]) {
    setvbuf(stdout, NULL, _IOLBF, 0);
    setvbuf(stdout, NULL, _IOLBF, 0);
    setvbuf(stderr, NULL, _IOLBF, 0);
    @autoreleasepool {
        BOOL list = NO, listOutputs = NO, listInputs = NO, connectOnly = NO, disconnectAfter = NO, allowOutputPending = NO, pairVirtual = NO, pairAfterConnect = NO;
        BOOL holdConnection = NO;
        NSString *selectOutputName = nil;
        NSString *selectInputName = nil;
        NSString *address = @"02:00:00:CA:00:21";
        for (int i = 1; i < argc; ++i) {
            NSString *arg = [NSString stringWithUTF8String:argv[i]];
            if ([arg isEqualToString:@"--list"]) list = YES;
            else if ([arg isEqualToString:@"--list-outputs"]) listOutputs = YES;
            else if ([arg isEqualToString:@"--list-inputs"]) listInputs = YES;
            else if ([arg isEqualToString:@"--connect-only"]) connectOnly = YES;
            else if ([arg isEqualToString:@"--allow-output-pending"]) allowOutputPending = YES;
            else if ([arg isEqualToString:@"--unity-cable-volume"]) unityCableVolume = YES;
            else if ([arg isEqualToString:@"--verify-only"]) verifyOnly = YES;
            else if ([arg isEqualToString:@"--pair-virtual"]) pairVirtual = YES;
            else if ([arg isEqualToString:@"--pair-after-connect"]) { pairVirtual = YES; pairAfterConnect = YES; }
            else if ([arg isEqualToString:@"--disconnect-after"]) disconnectAfter = YES;
            else if ([arg isEqualToString:@"--hold-connection"]) holdConnection = YES;
            else if ([arg isEqualToString:@"--select-output"] && i + 1 < argc) selectOutputName = [NSString stringWithUTF8String:argv[++i]];
            else if ([arg isEqualToString:@"--select-input"] && i + 1 < argc) selectInputName = [NSString stringWithUTF8String:argv[++i]];
            else if ([arg isEqualToString:@"--help"] || [arg isEqualToString:@"-h"]) {
                printUsage(); return 0;
            } else if ([arg hasPrefix:@"-"]) {
                printUsage(); return 64;
            } else {
                address = arg;
            }
        }
        if (list) { listPairedDevices(); return 0; }
        if (listOutputs) { listCoreAudioDevices(coreAudioOutputs(), "output"); return 0; }
        if (listInputs) { listCoreAudioDevices(coreAudioInputs(), "input"); return 0; }
        IOBluetoothDevice *device = [IOBluetoothDevice deviceWithAddressString:address];
        if (!device) {
            fprintf(stderr, "IOBluetooth could not create a device for address %s.\n", address.UTF8String);
            return 1;
        }
        BluetoothConnectRunner *runner = [BluetoothConnectRunner new];
        runner.device = device;
        runner.connectOnly = connectOnly;
        runner.disconnectAfter = disconnectAfter;
        runner.holdConnection = holdConnection;
        runner.allowOutputPending = allowOutputPending;
        runner.pairVirtual = pairVirtual;
        runner.pairAfterConnect = pairAfterConnect;
        runner.selectOutputName = selectOutputName;
        runner.selectInputName = selectInputName;
        [runner start];
        if (!runner.finished) CFRunLoopRun();
        return runner.exitCode;
    }
}
