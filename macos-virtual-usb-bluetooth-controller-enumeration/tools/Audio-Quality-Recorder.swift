import AVFoundation
import Foundation

func fail(_ message: String) -> Never {
    fputs("Audio-Quality-Recorder: \(message)\n", stderr)
    exit(1)
}

func captureInput(duration: Double, destination: URL) throws -> AVAudioFramePosition {
    let engine = AVAudioEngine()
    let input = engine.inputNode
    let inputFormat = input.outputFormat(forBus: 0)
    guard inputFormat.sampleRate > 0, inputFormat.channelCount > 0 else {
        throw NSError(domain: "Audio-Quality-Recorder", code: 1,
                      userInfo: [NSLocalizedDescriptionKey: "CoreAudio has no active input route"])
    }
    let outputFormat = AVAudioFormat(commonFormat: .pcmFormatInt16,
                                     sampleRate: inputFormat.sampleRate,
                                     channels: inputFormat.channelCount,
                                     interleaved: true)!
    guard let converter = AVAudioConverter(from: inputFormat, to: outputFormat) else {
        throw NSError(domain: "Audio-Quality-Recorder", code: 2,
                      userInfo: [NSLocalizedDescriptionKey: "could not create PCM converter"])
    }
    let settings: [String: Any] = [
        AVFormatIDKey: kAudioFormatLinearPCM,
        AVSampleRateKey: outputFormat.sampleRate,
        AVNumberOfChannelsKey: Int(outputFormat.channelCount),
        AVLinearPCMBitDepthKey: 16,
        AVLinearPCMIsFloatKey: false,
        AVLinearPCMIsBigEndianKey: false,
        AVLinearPCMIsNonInterleaved: false
    ]
    let file = try AVAudioFile(forWriting: destination, settings: settings,
                               commonFormat: .pcmFormatInt16, interleaved: true)
    let lock = NSLock()
    var callbackError: Error?
    var capturedFrames: AVAudioFramePosition = 0

    input.installTap(onBus: 0, bufferSize: 1024, format: inputFormat) { buffer, _ in
        let capacity = AVAudioFrameCount(ceil(Double(buffer.frameLength) * outputFormat.sampleRate / inputFormat.sampleRate) + 32)
        guard let converted = AVAudioPCMBuffer(pcmFormat: outputFormat, frameCapacity: capacity) else { return }
        var supplied = false
        var conversionError: NSError?
        let status = converter.convert(to: converted, error: &conversionError) { _, flag in
            if supplied { flag.pointee = .noDataNow; return nil }
            supplied = true
            flag.pointee = .haveData
            return buffer
        }
        lock.lock()
        defer { lock.unlock() }
        if let conversionError { callbackError = conversionError; return }
        if status == .error {
            callbackError = NSError(domain: "Audio-Quality-Recorder", code: 3,
                                    userInfo: [NSLocalizedDescriptionKey: "PCM conversion failed"])
            return
        }
        do {
            try file.write(from: converted)
            capturedFrames += AVAudioFramePosition(converted.frameLength)
        } catch { callbackError = error }
    }

    do { try engine.start() }
    catch {
        input.removeTap(onBus: 0)
        throw error
    }
    fputs("Recording CoreAudio input at \(Int(outputFormat.sampleRate)) Hz, \(outputFormat.channelCount) channel(s) for \(duration) seconds.\n", stderr)
    Thread.sleep(forTimeInterval: duration)
    engine.stop()
    input.removeTap(onBus: 0)
    lock.lock()
    let error = callbackError
    let frames = capturedFrames
    lock.unlock()
    if let error { throw error }
    if frames == 0 {
        throw NSError(domain: "Audio-Quality-Recorder", code: 4,
                      userInfo: [NSLocalizedDescriptionKey: "CoreAudio returned no input frames"])
    }
    // Returning releases AVAudioFile before the caller reads the WAV header;
    // deinitialization finalizes RIFF/data lengths on macOS.
    return frames
}

guard CommandLine.arguments.count == 3,
      let duration = Double(CommandLine.arguments[1]), duration >= 1, duration <= 60 else {
    fail("usage: Audio-Quality-Recorder SECONDS OUTPUT.wav (1...60)")
}
let destination = URL(fileURLWithPath: CommandLine.arguments[2])
do {
    try FileManager.default.createDirectory(at: destination.deletingLastPathComponent(), withIntermediateDirectories: true)
    let frames = try captureInput(duration: duration, destination: destination)
    print("Captured \(frames) frames to \(destination.path)")
} catch {
    fail("capture failed: \(error)")
}
