import AudioToolbox
import CoreAudio
import Foundation

// Plays a bounded test tone to one explicitly supplied Core Audio UID.
final class Tone {
    var phase = 0.0
    var callbacks = 0
    var errors = 0
    let lock = NSLock()
    func fill(_ buffer: AudioQueueBufferRef) {
        let count = Int(buffer.pointee.mAudioDataBytesCapacity) / MemoryLayout<Float>.size
        let samples = buffer.pointee.mAudioData.assumingMemoryBound(to: Float.self)
        for i in 0..<count {
            samples[i] = Float(0.10 * sin(phase))
            phase += 2 * .pi * 440 / 48000
            if phase >= 2 * .pi { phase -= 2 * .pi }
        }
        buffer.pointee.mAudioDataByteSize = UInt32(count * MemoryLayout<Float>.size)
    }
}
func check(_ s: OSStatus, _ name: String) {
    if s != noErr { fputs("\(name): OSStatus \(s)\n", stderr); exit(1) }
}
guard CommandLine.arguments.count == 2, CommandLine.arguments[1].hasSuffix(":output") else {
    fputs("Usage: OutputToneProbe DEVICE_UID:output\n", stderr); exit(2)
}
let requestedUID = CommandLine.arguments[1]
var devicesAddress = AudioObjectPropertyAddress(mSelector: kAudioHardwarePropertyDevices,
    mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
var size: UInt32 = 0
check(AudioObjectGetPropertyDataSize(AudioObjectID(kAudioObjectSystemObject), &devicesAddress, 0, nil, &size), "list devices")
var devices = [AudioDeviceID](repeating: 0, count: Int(size) / MemoryLayout<AudioDeviceID>.size)
check(devices.withUnsafeMutableBufferPointer {
    AudioObjectGetPropertyData(AudioObjectID(kAudioObjectSystemObject), &devicesAddress, 0, nil, &size, $0.baseAddress!)
}, "read devices")
let found = devices.contains { id in
    var address = AudioObjectPropertyAddress(mSelector: kAudioDevicePropertyDeviceUID,
        mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
    var value: Unmanaged<CFString>?
    var length = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
    guard AudioObjectGetPropertyData(id, &address, 0, nil, &length, &value) == noErr, let value else { return false }
    return (value.takeUnretainedValue() as String) == requestedUID
}
guard found else { fputs("Requested audio device is not currently enumerated.\n", stderr); exit(3) }
let tone = Tone()
let callback: AudioQueueOutputCallback = { user, queue, buffer in
    guard let user else { return }
    let tone = Unmanaged<Tone>.fromOpaque(user).takeUnretainedValue()
    tone.fill(buffer)
    let status = AudioQueueEnqueueBuffer(queue, buffer, 0, nil)
    tone.lock.lock()
    tone.callbacks += 1
    if status != noErr { tone.errors += 1 }
    tone.lock.unlock()
}
var format = AudioStreamBasicDescription(mSampleRate: 48000, mFormatID: kAudioFormatLinearPCM,
    mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
    mBytesPerPacket: 4, mFramesPerPacket: 1, mBytesPerFrame: 4,
    mChannelsPerFrame: 1, mBitsPerChannel: 32, mReserved: 0)
var queue: AudioQueueRef?
check(AudioQueueNewOutput(&format, callback, Unmanaged.passUnretained(tone).toOpaque(), nil, nil, 0, &queue), "create")
guard let queue else { exit(1) }
let uid = CommandLine.arguments[1] as CFString
var device = Unmanaged.passUnretained(uid)
check(AudioQueueSetProperty(queue, kAudioQueueProperty_CurrentDevice, &device,
    UInt32(MemoryLayout<Unmanaged<CFString>>.size)), "select device")
for _ in 0..<3 {
    var buffer: AudioQueueBufferRef?
    check(AudioQueueAllocateBuffer(queue, 4096, &buffer), "allocate")
    guard let buffer else { exit(1) }
    tone.fill(buffer)
    check(AudioQueueEnqueueBuffer(queue, buffer, 0, nil), "enqueue")
}
check(AudioQueueStart(queue, nil), "start")
Thread.sleep(forTimeInterval: 3)
check(AudioQueueStop(queue, true), "stop")
check(AudioQueueDispose(queue, true), "dispose")
print("Output callbacks=\(tone.callbacks) enqueueErrors=\(tone.errors)")
exit(tone.callbacks > 0 && tone.errors == 0 ? 0 : 1)
