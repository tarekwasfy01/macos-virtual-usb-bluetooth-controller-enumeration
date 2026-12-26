import AVFoundation
import Darwin
import Foundation

private func writeStdout(_ bytes: UnsafeRawPointer, count: Int) {
    var offset = 0
    while offset < count {
        let written = Darwin.write(STDOUT_FILENO, bytes.advanced(by: offset), count - offset)
        if written <= 0 {
            fputs("SCO microphone pipe closed.\n", stderr)
            exit(0)
        }
        offset += written
    }
}

private func bufferPeak(_ buffer: AVAudioPCMBuffer) -> Double {
    let frames = Int(buffer.frameLength)
    guard frames > 0 else { return 0 }
    switch buffer.format.commonFormat {
    case .pcmFormatFloat32:
        guard let samples = buffer.floatChannelData?.pointee else { return 0 }
        return (0..<frames).reduce(0.0) { max($0, abs(Double(samples[$1]))) }
    case .pcmFormatFloat64:
        return 0
    case .pcmFormatInt16:
        guard let samples = buffer.int16ChannelData?.pointee else { return 0 }
        return Double((0..<frames).reduce(Int32(0)) { max($0, abs(Int32(samples[$1]))) }) / Double(Int16.max)
    case .pcmFormatInt32:
        guard let samples = buffer.int32ChannelData?.pointee else { return 0 }
        return (0..<frames).reduce(0.0) { max($0, abs(Double(samples[$1]) / Double(Int32.max))) }
    case .otherFormat:
        return 0
    @unknown default:
        return 0
    }
}

private func runTestTone() -> Never {
    let interval = useconds_t(3_750)
    var sampleIndex = 0
    while true {
        var packet = [Int16](repeating: 0, count: 30)
        for i in packet.indices {
            let phase = 2.0 * Double.pi * 440.0 * Double(sampleIndex) / 8000.0
            packet[i] = Int16(12_000.0 * sin(phase))
            sampleIndex += 1
        }
        packet.withUnsafeBytes { bytes in
            if let base = bytes.baseAddress {
                writeStdout(base, count: bytes.count)
            }
        }
        usleep(interval)
    }
}

private func convertBufferToPCM(_ input: AVAudioPCMBuffer,
                               converter: AVAudioConverter,
                               outputFormat: AVAudioFormat) -> AVAudioPCMBuffer? {
    let ratio = outputFormat.sampleRate / input.format.sampleRate
    let capacity = AVAudioFrameCount(ceil(Double(input.frameLength) * ratio) + 32)
    guard let output = AVAudioPCMBuffer(pcmFormat: outputFormat, frameCapacity: capacity) else {
        fputs("Could not allocate a PCM conversion buffer.\n", stderr)
        return nil
    }
    var suppliedInput = false
    var conversionError: NSError?
    let status = converter.convert(to: output, error: &conversionError) { _, inputStatus in
        if suppliedInput {
            inputStatus.pointee = .noDataNow
            return nil
        }
        suppliedInput = true
        inputStatus.pointee = .haveData
        return input
    }
    if let conversionError {
        fputs("PCM conversion failed: \(conversionError.localizedDescription)\n", stderr)
        return nil
    }
    guard status != .error, output.frameLength > 0 else { return nil }
    return output
}

private func runConverterTestTone() -> Never {
    guard let inputFormat = AVAudioFormat(commonFormat: .pcmFormatFloat32,
                                          sampleRate: 48_000,
                                          channels: 2,
                                          interleaved: false),
          let outputFormat = AVAudioFormat(commonFormat: .pcmFormatInt16,
                                           sampleRate: 8_000,
                                           channels: 1,
                                           interleaved: false),
          let converter = AVAudioConverter(from: inputFormat, to: outputFormat) else {
        fputs("Could not create the 48-kHz-to-8-kHz test converter.\n", stderr)
        exit(2)
    }

    let sourceFrames: AVAudioFrameCount = 1_024
    var sampleIndex = 0
    while true {
        guard let input = AVAudioPCMBuffer(pcmFormat: inputFormat, frameCapacity: sourceFrames),
              let channels = input.floatChannelData else {
            fputs("Could not allocate the converter test source buffer.\n", stderr)
            exit(2)
        }
        input.frameLength = sourceFrames
        for frame in 0..<Int(sourceFrames) {
            let phase = 2.0 * Double.pi * 440.0 * Double(sampleIndex) / 48_000.0
            let sample = Float(0.5 * sin(phase))
            channels[0][frame] = sample
            channels[1][frame] = sample
            sampleIndex += 1
        }
        if let output = convertBufferToPCM(input, converter: converter, outputFormat: outputFormat),
           let samples = output.int16ChannelData?.pointee {
            writeStdout(UnsafeRawPointer(samples), count: Int(output.frameLength) * MemoryLayout<Int16>.size)
        }
        Thread.sleep(forTimeInterval: Double(sourceFrames) / 48_000.0)
    }
}

if CommandLine.arguments.contains("--tone") {
    runTestTone()
}
if CommandLine.arguments.contains("--converter-tone") {
    runConverterTestTone()
}

let permission = DispatchSemaphore(value: 0)
var microphoneGranted = false
AVCaptureDevice.requestAccess(for: .audio) { granted in
    microphoneGranted = granted
    permission.signal()
}
if permission.wait(timeout: .now() + 60) == .timedOut || !microphoneGranted {
    fputs("Microphone permission was not granted. Allow it in System Settings > Privacy & Security > Microphone, then retry.\n", stderr)
    exit(3)
}

let engine = AVAudioEngine()
let inputNode = engine.inputNode
let inputFormat = inputNode.outputFormat(forBus: 0)
guard inputFormat.sampleRate > 0, inputFormat.channelCount > 0 else {
    fputs("No active microphone input format is available.\n", stderr)
    exit(2)
}

guard let pcm8kMono = AVAudioFormat(commonFormat: .pcmFormatInt16,
                                    sampleRate: 8_000,
                                    channels: 1,
                                    interleaved: false),
      let converter = AVAudioConverter(from: inputFormat, to: pcm8kMono) else {
    fputs("Could not create the microphone-to-8-kHz PCM converter.\n", stderr)
    exit(2)
}

var loggedFirstTap = false
inputNode.installTap(onBus: 0, bufferSize: 1_024, format: inputFormat) { input, _ in
    if !loggedFirstTap {
        fputs("CoreAudio input: \(inputFormat.sampleRate) Hz, \(inputFormat.channelCount) channel(s), \(input.frameLength) frames; peak=\(bufferPeak(input))\n", stderr)
    }
    guard let output = convertBufferToPCM(input, converter: converter, outputFormat: pcm8kMono),
          let samples = output.int16ChannelData?.pointee else { return }
    if !loggedFirstTap {
        fputs("8-kHz converter output: \(output.frameLength) frames; peak=\(bufferPeak(output))\n", stderr)
        loggedFirstTap = true
    }
    writeStdout(UnsafeRawPointer(samples), count: Int(output.frameLength) * MemoryLayout<Int16>.size)
}

do {
    engine.prepare()
    try engine.start()
} catch {
    fputs("Could not start microphone capture: \(error.localizedDescription)\n", stderr)
    exit(2)
}

fputs("Capturing the default microphone as mono 16-bit PCM at 8 kHz.\n", stderr)
while true {
    Thread.sleep(forTimeInterval: 1)
}
