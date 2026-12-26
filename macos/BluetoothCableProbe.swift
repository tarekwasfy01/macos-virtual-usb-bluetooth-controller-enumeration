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
    var inputEnqueueErrors = [OSStatus]()
    var stopping = false
    var inputCallbacks = 0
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
    state.lock.lock()
    defer { state.lock.unlock() }
    guard !state.stopping else { return }
    state.render(buffer)
    let status = AudioQueueEnqueueBuffer(queue, buffer, 0, nil)
    state.outputCallbacks += 1
    if status != noErr && state.outputEnqueueErrors.count < 8 { state.outputEnqueueErrors.append(status) }
}
let inputCallback: AudioQueueInputCallback = { user, queue, buffer, _, _, _ in
    guard let user else { return }
    let state = Unmanaged<ProbeState>.fromOpaque(user).takeUnretainedValue()
    state.receive(buffer)
    state.lock.lock()
    defer { state.lock.unlock() }
    guard !state.stopping else { return }
    state.inputCallbacks += 1
    let status = AudioQueueEnqueueBuffer(queue, buffer, 0, nil)
    if status != noErr && state.inputEnqueueErrors.count < 8 { state.inputEnqueueErrors.append(status) }
}

func fail(_ message: String) -> Never {
    fputs("Cable probe failed: \(message)\n", stderr)
    exit(2)
}
func check(_ status: OSStatus, _ operation: String) {
    if status != noErr { fail("\(operation) OSStatus=\(status)") }
}
func statusDescription(_ status: OSStatus) -> String {
    switch status {
    case -66632: return "kAudioQueueErr_EnqueueDuringReset (queue is resetting)"
    default: return "OSStatus=\(status)"
    }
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
let inputOnly = args.contains("--input-only")
let positional = Array(args.dropFirst().filter { !$0.hasPrefix("--") })
guard positional.count == 2 || positional.count == 3 else {
    fail("usage: probe OUTPUT_UID_TOKEN INPUT_UID_TOKEN [HZ] [--input-only]")
}
let frequency = positional.count == 3 ? Double(positional[2]) ?? 0 : 440
guard (100...3000).contains(frequency) else { fail("frequency must be 100–3000 Hz") }
let outputUID: CFString? = inputOnly ? nil : deviceUID(positional[0], kAudioDevicePropertyScopeOutput)
let inputUID = deviceUID(positional[1], kAudioDevicePropertyScopeInput)
let state = ProbeState(frequency: frequency)
let context = Unmanaged.passUnretained(state).toOpaque()
var format = AudioStreamBasicDescription(mSampleRate: 48000, mFormatID: kAudioFormatLinearPCM,
    mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
    mBytesPerPacket: 4, mFramesPerPacket: 1, mBytesPerFrame: 4,
    mChannelsPerFrame: 1, mBitsPerChannel: 32, mReserved: 0)
var input: AudioQueueRef?
var output: AudioQueueRef?
check(AudioQueueNewInput(&format, inputCallback, context, nil, nil, 0, &input), "create input")
if !inputOnly { check(AudioQueueNewOutput(&format, outputCallback, context, nil, nil, 0, &output), "create output") }
guard let input else { fail("missing input queue") }
var inUID = Unmanaged.passUnretained(inputUID)
check(AudioQueueSetProperty(input, kAudioQueueProperty_CurrentDevice, &inUID, UInt32(MemoryLayout<Unmanaged<CFString>>.size)), "select input")
if let output, let outputUID {
    var outUID = Unmanaged.passUnretained(outputUID)
    check(AudioQueueSetProperty(output, kAudioQueueProperty_CurrentDevice, &outUID, UInt32(MemoryLayout<Unmanaged<CFString>>.size)), "select output")
}
for _ in 0..<3 {
    var inBuffer: AudioQueueBufferRef?
    check(AudioQueueAllocateBuffer(input, 4096, &inBuffer), "allocate input")
    guard let inBuffer else { fail("missing input buffer") }
    check(AudioQueueEnqueueBuffer(input, inBuffer, 0, nil), "enqueue input")
    if let output {
        var outBuffer: AudioQueueBufferRef?
        check(AudioQueueAllocateBuffer(output, 4096, &outBuffer), "allocate output")
        guard let outBuffer else { fail("missing output buffer") }
        state.render(outBuffer)
        check(AudioQueueEnqueueBuffer(output, outBuffer, 0, nil), "enqueue output")
    }
}
// Request the HFP microphone first. Starting it may make CoreAudio rebuild
// Bluetooth queues; start output only after that route change can settle.
fputs("PROBE starting input\n", stderr)
check(AudioQueueStart(input, nil), "start input")
fputs("PROBE input start returned\n", stderr)
let inputStartupDeadline = Date().addingTimeInterval(2)
while Date() < inputStartupDeadline {
    state.lock.lock()
    let hasInputCallback = state.inputCallbacks > 0
    state.lock.unlock()
    if hasInputCallback { break }
    Thread.sleep(forTimeInterval: 0.02)
}
Thread.sleep(forTimeInterval: 0.25)
if let output {
    fputs("PROBE starting output\n", stderr)
    check(AudioQueueStart(output, nil), "start output")
    fputs("PROBE output start returned\n", stderr)
}
Thread.sleep(forTimeInterval: 5)
fputs("PROBE stopping queues\n", stderr)
state.lock.lock()
state.stopping = true
state.lock.unlock()
if let output {
    _ = AudioQueueStop(output, true)
    _ = AudioQueueDispose(output, true)
}
_ = AudioQueueStop(input, true)
_ = AudioQueueDispose(input, true)
state.lock.lock()
let samples = Array(state.samples.dropFirst(min(24000, state.samples.count)))
let outputCallbacks = state.outputCallbacks
let outputErrors = state.outputEnqueueErrors
let inputErrors = state.inputEnqueueErrors
let inputCallbacks = state.inputCallbacks
state.lock.unlock()
guard samples.count >= 4800 else { fail("insufficient input samples") }
var energy = 0.0, sine = 0.0, cosine = 0.0, peak = 0.0
for (i, sample) in samples.enumerated() {
    let x = Double(sample)
    energy += x * x
    peak = max(peak, abs(x))
    let angle = 2 * Double.pi * frequency * Double(i) / state.rate
    sine += x * sin(angle)
    cosine += x * cos(angle)
}
let rms = sqrt(energy / Double(samples.count))
let tone = sqrt(2 * (sine * sine + cosine * cosine)) / Double(samples.count)
let fraction = rms > 0 ? min(1, tone / rms) : 0
let passed = rms >= 0.00316 && fraction >= 0.6 && outputErrors.isEmpty && inputErrors.isEmpty
let report: [String: Any] = ["passed": passed, "samples": samples.count, "tone_hz": frequency,
    "output_callbacks": outputCallbacks, "output_enqueue_errors": outputErrors,
    "output_enqueue_error_details": outputErrors.map(statusDescription),
    "input_callbacks": inputCallbacks, "input_enqueue_errors": inputErrors,
    "input_enqueue_error_details": inputErrors.map(statusDescription),
    "rms_dbfs": rms > 0 ? 20 * log10(rms) : -160,
    "peak": peak, "tone_fraction": fraction]
let json = try JSONSerialization.data(withJSONObject: report, options: [.sortedKeys])
print(String(decoding: json, as: UTF8.self))
exit(passed ? 0 : 1)
