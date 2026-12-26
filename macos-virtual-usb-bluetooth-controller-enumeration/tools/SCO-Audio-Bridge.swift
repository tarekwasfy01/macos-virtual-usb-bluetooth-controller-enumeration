import AVFoundation
import AudioToolbox
import Darwin
import Foundation

private let wideband = CommandLine.arguments.contains("--wideband")
private let pcmRate = wideband ? 16_000.0 : 8_000.0
private let samplesPerSCOFrame = 30

private func writeStdout(_ bytes: UnsafeRawPointer, count: Int) {
    var offset = 0
    while offset < count {
        let written = Darwin.write(STDOUT_FILENO, bytes.advanced(by: offset), count - offset)
        if written <= 0 { exit(0) }
        offset += written
    }
}

private func readExactStdin(_ count: Int) -> [UInt8]? {
    var bytes = [UInt8](repeating: 0, count: count)
    var offset = 0
    while offset < count {
        let received = bytes.withUnsafeMutableBytes { raw in
            Darwin.read(STDIN_FILENO, raw.baseAddress!.advanced(by: offset), count - offset)
        }
        if received <= 0 { return nil }
        offset += received
    }
    return bytes
}

private func convert(_ input: AVAudioPCMBuffer,
                     with converter: AVAudioConverter,
                     to outputFormat: AVAudioFormat) -> AVAudioPCMBuffer? {
    let ratio = outputFormat.sampleRate / input.format.sampleRate
    let capacity = AVAudioFrameCount(ceil(Double(input.frameLength) * ratio) + 32)
    guard let output = AVAudioPCMBuffer(pcmFormat: outputFormat, frameCapacity: capacity) else { return nil }
    var supplied = false
    var error: NSError?
    let status = converter.convert(to: output, error: &error) { _, inputStatus in
        guard !supplied else {
            inputStatus.pointee = .noDataNow
            return nil
        }
        supplied = true
        inputStatus.pointee = .haveData
        return input
    }
    if let error {
        fputs("SCO audio conversion failed: \(error.localizedDescription)\n", stderr)
        return nil
    }
    return status == .error || output.frameLength == 0 ? nil : output
}

private func runTone() -> Never {
    var sampleIndex = 0
    while true {
        var samples = [Int16](repeating: 0, count: samplesPerSCOFrame)
        for i in samples.indices {
            let phase = 2.0 * Double.pi * 440.0 * Double(sampleIndex) / pcmRate
            samples[i] = Int16(12_000.0 * sin(phase))
            sampleIndex += 1
        }
        samples.withUnsafeBytes { bytes in
            if let base = bytes.baseAddress { writeStdout(base, count: bytes.count) }
        }
        usleep(3_750)
    }
}

let playbackOnly = CommandLine.arguments.contains("--playback-only")
let testTone = CommandLine.arguments.contains("--test-tone")
if wideband && (playbackOnly || testTone) {
    fputs("--wideband requires live HFP bridge mode.\n", stderr)
    exit(2)
}
if testTone { runTone() }

guard let scoPCMFormat = AVAudioFormat(commonFormat: .pcmFormatInt16,
                                sampleRate: pcmRate,
                                channels: 1,
                                interleaved: false) else {
    fputs("Could not create the SCO PCM format.\n", stderr)
    exit(2)
}

// AVAudioPlayerNode construction raises an Objective-C exception rather than
// a Swift Error if Core Audio has no registered default output component.
// Keep this guard so unavailable/headless audio exits cleanly and can be
// reported through the bridge's readiness channel.
var outputUnitDescription = AudioComponentDescription(
    componentType: kAudioUnitType_Output,
    componentSubType: kAudioUnitSubType_DefaultOutput,
    componentManufacturer: kAudioUnitManufacturer_Apple,
    componentFlags: 0,
    componentFlagsMask: 0)
guard AudioComponentFindNext(nil, &outputUnitDescription) != nil else {
    fputs("Core Audio unavailable: the default output Audio Unit is not registered.\n", stderr)
    exit(3)
}

let engine = AVAudioEngine()
let player = AVAudioPlayerNode()
engine.attach(player)
engine.connect(player, to: engine.mainMixerNode, format: scoPCMFormat)

if !playbackOnly {
    AVCaptureDevice.requestAccess(for: .audio) { granted in
        if !granted {
            fputs("Microphone permission denied; SCO microphone frames will be silent.\n", stderr)
        }
    }

    let inputNode = engine.inputNode
    let inputFormat = inputNode.outputFormat(forBus: 0)
    let inputConverter = AVAudioConverter(from: inputFormat, to: scoPCMFormat)
    if let inputConverter, inputFormat.sampleRate > 0 {
        inputNode.installTap(onBus: 0, bufferSize: 1_024, format: inputFormat) { input, _ in
            guard let output = convert(input, with: inputConverter, to: scoPCMFormat),
                  let samples = output.int16ChannelData?.pointee else { return }
            writeStdout(UnsafeRawPointer(samples), count: Int(output.frameLength) * MemoryLayout<Int16>.size)
        }
    } else {
        fputs("No active microphone input; SCO microphone frames will be silent.\n", stderr)
    }
}

do {
    engine.prepare()
    try engine.start()
    player.play()
    fputs("Core Audio engine started; SCO PCM \(Int(pcmRate)) Hz.\n", stderr)
} catch {
    fputs("Could not start Core Audio bridge: \(error.localizedDescription)\n", stderr)
    exit(2)
}

DispatchQueue.global(qos: .userInitiated).async {
    var playbackFormat: AVAudioFormat? = playbackOnly ? nil : scoPCMFormat
    while let header = readExactStdin(7) {
        let rate = UInt32(header[0]) | (UInt32(header[1]) << 8) | (UInt32(header[2]) << 16) | (UInt32(header[3]) << 24)
        let channels = Int(header[4])
        let frames = Int(header[5]) | (Int(header[6]) << 8)
        guard rate >= 8_000, rate <= 192_000, channels == 1 || channels == 2, frames > 0,
              let bytes = readExactStdin(frames * channels * 2),
              let format = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: Double(rate), channels: AVAudioChannelCount(channels), interleaved: false),
              let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(frames)),
              let channelData = buffer.int16ChannelData else { continue }
        if playbackFormat == nil {
            playbackFormat = format
            engine.connect(player, to: engine.mainMixerNode, format: format)
        }
        guard playbackFormat == format else {
            fputs("Unexpected PCM playback format: \(rate) Hz, \(channels) channels.\n", stderr)
            continue
        }
        buffer.frameLength = AVAudioFrameCount(frames)
        for frame in 0..<frames {
            for channel in 0..<channels {
                let offset = (frame * channels + channel) * 2
                channelData[channel][frame] = Int16(bitPattern: UInt16(bytes[offset]) | (UInt16(bytes[offset + 1]) << 8))
            }
        }
        player.scheduleBuffer(buffer, completionHandler: nil)
    }
    exit(0)
}

fputs(playbackOnly ? "Core Audio A2DP playback bridge active.\n" : "Core Audio HFP bridge active: full-duplex microphone and PCM speaker.\n", stderr)
while true { Thread.sleep(forTimeInterval: 1) }
