import AudioToolbox
import CoreAudio
import Foundation

// A bounded, device-specific probe. It never changes the system default routes.
final class ProbeState {
    let frequency: Double
    init(frequency: Double) { self.frequency = frequency }
    let lock = NSLock()
    var phase = 0.0
    var samples = [Float]()
    var outputCallbacks = 0
    var outputEnqueueErrors = [OSStatus]()
    let rate = 48000.0
    func render(_ buffer: AudioQueueBufferRef) {
        let n = Int(buffer.pointee.mAudioDataBytesCapacity) / MemoryLayout<Float>.size
        let data = buffer.pointee.mAudioData.assumingMemoryBound(to: Float.self)
        for i in 0..<n {
            data[i] = Float(0.10 * sin(phase))
            phase += 2 * .pi * frequency / rate
            if phase >= 2 * .pi { phase -= 2 * .pi }
        }
        buffer.pointee.mAudioDataByteSize = UInt32(n * MemoryLayout<Float>.size)
    }
    func receive(_ buffer: AudioQueueBufferRef) {
        let n = Int(buffer.pointee.mAudioDataByteSize) / MemoryLayout<Float>.size
        let data = buffer.pointee.mAudioData.assumingMemoryBound(to: Float.self)
        lock.lock()
        if samples.count < 48000 * 8 {
            samples.append(contentsOf: UnsafeBufferPointer(start: data, count: min(n, 48000 * 8 - samples.count)))
        }
        lock.unlock()
    }
}
let outputCallback: AudioQueueOutputCallback = { user, queue, buffer in
    guard let user else { return }
    let state = Unmanaged<ProbeState>.fromOpaque(user).takeUnretainedValue()
    state.render(buffer)
    let status = AudioQueueEnqueueBuffer(queue, buffer, 0, nil)
    state.lock.lock()
    state.outputCallbacks += 1
    if status != noErr && state.outputEnqueueErrors.count < 8 { state.outputEnqueueErrors.append(status) }
    state.lock.unlock()
}
let inputCallback: AudioQueueInputCallback = { user, queue, buffer, _, _, _ in
    guard let user else { return }
    Unmanaged<ProbeState>.fromOpaque(user).takeUnretainedValue().receive(buffer)
    _ = AudioQueueEnqueueBuffer(queue, buffer, 0, nil)
}

func fail(_ message: String) -> Never {
    fputs("Cable probe failed: \(message)\n", stderr)
    exit(2)
}
func check(_ status: OSStatus, _ operation: String) {
    if status != noErr { fail("\(operation) OSStatus=\(status)") }
}
func deviceUID(_ token: String, _ scope: AudioObjectPropertyScope) -> CFString {
    var address = AudioObjectPropertyAddress(mSelector: kAudioHardwarePropertyDevices,
        mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
    var size: UInt32 = 0
    check(AudioObjectGetPropertyDataSize(AudioObjectID(kAudioObjectSystemObject), &address, 0, nil, &size), "list devices")
    var ids = [AudioDeviceID](repeating: 0, count: Int(size) / MemoryLayout<AudioDeviceID>.size)
    if ids.isEmpty { fail("no CoreAudio devices") }
    check(ids.withUnsafeMutableBufferPointer {
        AudioObjectGetPropertyData(AudioObjectID(kAudioObjectSystemObject), &address, 0, nil, &size, $0.baseAddress!)
    }, "read devices")
    var matches: [String] = []
    for id in ids {
        var streams = AudioObjectPropertyAddress(mSelector: kAudioDevicePropertyStreamConfiguration,
            mScope: scope, mElement: kAudioObjectPropertyElementMain)
        var streamSize: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(id, &streams, 0, nil, &streamSize) == noErr,
              streamSize >= MemoryLayout<AudioBufferList>.size else { continue }
        let raw = UnsafeMutableRawPointer.allocate(byteCount: Int(streamSize), alignment: MemoryLayout<AudioBufferList>.alignment)
        defer { raw.deallocate() }
        guard AudioObjectGetPropertyData(id, &streams, 0, nil, &streamSize, raw) == noErr else { continue }
        let buffers = UnsafeMutableAudioBufferListPointer(raw.assumingMemoryBound(to: AudioBufferList.self))
        guard buffers.contains(where: { $0.mNumberChannels > 0 }) else { continue }
        if token.hasPrefix("name:") {
            var nameAddress = AudioObjectPropertyAddress(mSelector: kAudioObjectPropertyName,
                mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
            var name: Unmanaged<CFString>?
            var nameSize = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
            guard AudioObjectGetPropertyData(id, &nameAddress, 0, nil, &nameSize, &name) == noErr,
                  let name, (name.takeUnretainedValue() as String) == String(token.dropFirst(5)) else { continue }
        }
        var uidAddress = AudioObjectPropertyAddress(mSelector: kAudioDevicePropertyDeviceUID,
            mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
        var uid: Unmanaged<CFString>?
        var uidSize = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
        if AudioObjectGetPropertyData(id, &uidAddress, 0, nil, &uidSize, &uid) == noErr, let uid {
            let value = uid.takeUnretainedValue() as String
            if token.hasPrefix("name:") || value.range(of: token, options: .caseInsensitive) != nil { matches.append(value) }
        }
    }
    guard matches.count == 1 else { fail("expected one matching device for \(token), found \(matches.count)") }
    return matches[0] as CFString
}
let args = CommandLine.arguments
guard (3...5).contains(args.count) else { fail("usage: probe OUTPUT_UID_TOKEN INPUT_UID_TOKEN [OUTPUT_HZ [EXPECTED_INPUT_HZ]]") }
let frequency = args.count >= 4 ? Double(args[3]) ?? 0 : 440
let inputFrequency = args.count == 5 ? Double(args[4]) ?? 0 : frequency
guard (100...3000).contains(frequency), (100...3000).contains(inputFrequency) else {
    fail("frequencies must be 100–3000 Hz")
}
let outputUID = deviceUID(args[1], kAudioDevicePropertyScopeOutput)
let inputUID = deviceUID(args[2], kAudioDevicePropertyScopeInput)
let state = ProbeState(frequency: frequency)
let context = Unmanaged.passUnretained(state).toOpaque()
var format = AudioStreamBasicDescription(mSampleRate: 48000, mFormatID: kAudioFormatLinearPCM,
    mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
    mBytesPerPacket: 4, mFramesPerPacket: 1, mBytesPerFrame: 4,
    mChannelsPerFrame: 1, mBitsPerChannel: 32, mReserved: 0)
var input: AudioQueueRef?
var output: AudioQueueRef?
check(AudioQueueNewInput(&format, inputCallback, context, nil, nil, 0, &input), "create input")
check(AudioQueueNewOutput(&format, outputCallback, context, nil, nil, 0, &output), "create output")
guard let input, let output else { fail("missing queues") }
var inUID = Unmanaged.passUnretained(inputUID)
var outUID = Unmanaged.passUnretained(outputUID)
check(AudioQueueSetProperty(input, kAudioQueueProperty_CurrentDevice, &inUID, UInt32(MemoryLayout<Unmanaged<CFString>>.size)), "select input")
check(AudioQueueSetProperty(output, kAudioQueueProperty_CurrentDevice, &outUID, UInt32(MemoryLayout<Unmanaged<CFString>>.size)), "select output")
for _ in 0..<3 {
    var inBuffer: AudioQueueBufferRef?
    var outBuffer: AudioQueueBufferRef?
    check(AudioQueueAllocateBuffer(input, 4096, &inBuffer), "allocate input")
    check(AudioQueueAllocateBuffer(output, 4096, &outBuffer), "allocate output")
    guard let inBuffer, let outBuffer else { fail("missing buffers") }
    check(AudioQueueEnqueueBuffer(input, inBuffer, 0, nil), "enqueue input")
    state.render(outBuffer)
    check(AudioQueueEnqueueBuffer(output, outBuffer, 0, nil), "enqueue output")
}
// Establish A2DP before requesting the separate hands-free microphone.
// Starting input first can make CoreAudio reconfigure the Bluetooth route
// while the output queue is still starting.
fputs("PROBE starting output\n", stderr)
check(AudioQueueStart(output, nil), "start output")
Thread.sleep(forTimeInterval: 0.75)
fputs("PROBE starting input\n", stderr)
check(AudioQueueStart(input, nil), "start input")
Thread.sleep(forTimeInterval: 5)
fputs("PROBE stopping queues\n", stderr)
_ = AudioQueueStop(output, true)
_ = AudioQueueStop(input, true)
_ = AudioQueueDispose(output, true)
_ = AudioQueueDispose(input, true)
state.lock.lock()
let samples = Array(state.samples.dropFirst(min(24000, state.samples.count)))
let outputCallbacks = state.outputCallbacks
let outputErrors = state.outputEnqueueErrors
state.lock.unlock()
guard samples.count >= 4800 else { fail("insufficient input samples") }
var energy = 0.0, sine = 0.0, cosine = 0.0, peak = 0.0
for (i, sample) in samples.enumerated() {
    let x = Double(sample)
    energy += x * x
    peak = max(peak, abs(x))
    let angle = 2 * Double.pi * inputFrequency * Double(i) / state.rate
    sine += x * sin(angle)
    cosine += x * cos(angle)
}
let rms = sqrt(energy / Double(samples.count))
let tone = sqrt(2 * (sine * sine + cosine * cosine)) / Double(samples.count)
let fraction = rms > 0 ? min(1, tone / rms) : 0
let passed = rms >= 0.00316 && fraction >= 0.6
let report: [String: Any] = ["passed": passed, "samples": samples.count, "tone_hz": inputFrequency, "output_tone_hz": frequency,
    "output_callbacks": outputCallbacks, "output_enqueue_errors": outputErrors,
    "rms_dbfs": rms > 0 ? 20 * log10(rms) : -160,
    "peak": peak, "tone_fraction": fraction]
let json = try JSONSerialization.data(withJSONObject: report, options: [.sortedKeys])
print(String(decoding: json, as: UTF8.self))
exit(passed ? 0 : 1)
