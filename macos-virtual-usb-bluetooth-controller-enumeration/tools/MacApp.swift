import SwiftUI

struct VirtualDevice: Identifiable, Codable, Hashable {
    var id: Int
    var enabled: Bool
    var name: String
    var address: String
    var kind: String
}

struct DeviceConfiguration: Codable {
    var devices: [VirtualDevice]
}

@MainActor
final class Studio: ObservableObject {
    @Published var devices: [VirtualDevice] = []
    @Published var selectedID: Int?
    @Published var running = false
    @Published var status = "Server stopped"
    @Published var log = ""
    @Published var listen = "0.0.0.0:3240"
    private var process: Process?
    private var logPipe: Pipe?

    let kinds: [(String, String)] = [
        ("audio-headset", "Headset (A2DP + Hands-Free)"),
        ("audio-speaker", "Speaker / Headphones (A2DP)"),
        ("audio-handsfree", "Hands-Free (HFP)"),
        ("keyboard", "Keyboard"), ("mouse", "Mouse"),
        ("keyboard-mouse", "Keyboard + Mouse"), ("gamepad", "Gamepad")
    ]

    var configURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/VirtualBluetoothDeviceStudio/devices.json")
    }
    var outputURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/Application Support/VirtualBluetoothDeviceStudio/Output")
    }
    var serverURL: URL {
        Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers/VirtualBluetoothDeviceStudioServer")
    }

    init() { load() }

    func load() {
        if let data = try? Data(contentsOf: configURL),
           let loaded = try? JSONDecoder().decode(DeviceConfiguration.self, from: data), !loaded.devices.isEmpty {
            devices = loaded.devices.sorted { $0.id < $1.id }
        } else {
            devices = [VirtualDevice(id: 1, enabled: true, name: "Virtual Bluetooth Headset", address: "02:00:00:CA:00:21", kind: "audio-headset")]
            save()
        }
        selectedID = devices.first?.id
    }

    func save() {
        do {
            try FileManager.default.createDirectory(at: configURL.deletingLastPathComponent(), withIntermediateDirectories: true)
            let data = try JSONEncoder().encode(DeviceConfiguration(devices: devices.sorted { $0.id < $1.id }))
            try data.write(to: configURL, options: .atomic)
            status = "Devices saved"
        } catch { status = "Save failed: \(error.localizedDescription)" }
    }

    func add() {
        let id = (devices.map(\.id).max() ?? 0) + 1
        devices.append(VirtualDevice(id: id, enabled: true, name: "Virtual Bluetooth Device \(id)", address: String(format: "02:00:00:CA:%02X:%02X", (id >> 8) & 255, id & 255), kind: "audio-headset"))
        selectedID = id
        save()
    }

    func removeSelected() {
        guard let id = selectedID else { return }
        devices.removeAll { $0.id == id }
        selectedID = devices.first?.id
        save()
    }

    var selected: Binding<VirtualDevice>? {
        guard let selectedID, let index = devices.firstIndex(where: { $0.id == selectedID }) else { return nil }
        return Binding(get: { self.devices[index] }, set: { self.devices[index] = $0 })
    }

    func start() {
        guard !running else { return }
        guard FileManager.default.isExecutableFile(atPath: serverURL.path) else {
            status = "Server binary missing from app bundle"
            return
        }
        save()
        do {
            try FileManager.default.createDirectory(at: outputURL, withIntermediateDirectories: true)
            let task = Process(); let pipe = Pipe()
            task.executableURL = serverURL
            task.arguments = ["--console", "--listen", listen, "--output", outputURL.path]
            task.standardOutput = pipe; task.standardError = pipe
            task.terminationHandler = { [weak self] task in
                Task { @MainActor in self?.running = false; self?.status = "Server stopped (\(task.terminationStatus))" }
            }
            pipe.fileHandleForReading.readabilityHandler = { [weak self] handle in
                let data = handle.availableData
                guard !data.isEmpty, let text = String(data: data, encoding: .utf8) else { return }
                Task { @MainActor in self?.log = String((self?.log ?? "") + text.suffix(6000)); self?.status = "Server running on \(self?.listen ?? "")" }
            }
            try task.run(); process = task; logPipe = pipe; running = true; status = "Starting server…"
        } catch { status = "Server start failed: \(error.localizedDescription)" }
    }

    func stop() {
        process?.terminate(); process = nil; running = false; status = "Stopping server…"
    }
}

struct ContentView: View {
    @StateObject private var studio = Studio()

    var body: some View {
        VStack(spacing: 12) {
            HStack {
                Text("Virtual Bluetooth Devices").font(.title2.weight(.semibold))
                Spacer()
                Button("−", action: studio.removeSelected).disabled(studio.selectedID == nil)
                Button("＋", action: studio.add)
            }
            HStack(spacing: 12) {
                List(selection: $studio.selectedID) {
                    ForEach(studio.devices) { device in
                        HStack(spacing: 8) {
                            Circle().fill(device.enabled ? .green : .gray).frame(width: 8, height: 8)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(device.name).lineLimit(1)
                                Text(device.address).font(.caption.monospaced()).foregroundStyle(.secondary)
                            }
                            Spacer(minLength: 0)
                        }.tag(device.id)
                    }
                }.frame(width: 260)
                if let selected = studio.selected {
                    Form {
                        Toggle("Enabled / discoverable", isOn: selected.enabled)
                        TextField("Device name", text: selected.name)
                        TextField("Bluetooth address", text: selected.address).font(.system(.body, design: .monospaced))
                        Picker("Device type", selection: selected.kind) {
                            ForEach(studio.kinds, id: \.0) { Text($0.1).tag($0.0) }
                        }
                        Text("Bluetooth address is shown to pairing hosts.").font(.caption).foregroundStyle(.secondary)
                    }
                } else {
                    VStack { Image(systemName: "dot.radiowaves.left.and.right"); Text("No devices") }
                }
            }
            HStack {
                TextField("USB/IP listen address", text: $studio.listen).textFieldStyle(.roundedBorder).frame(width: 220)
                Button(studio.running ? "Stop Server" : "Start Server") { studio.running ? studio.stop() : studio.start() }
                    .keyboardShortcut(.defaultAction)
                Text(studio.status).font(.callout).foregroundStyle(studio.running ? .green : .secondary)
                Spacer()
                Button("Save Devices", action: studio.save)
            }
            ScrollView { Text(studio.log.isEmpty ? "Server logs will appear here." : studio.log).frame(maxWidth: .infinity, alignment: .leading).font(.system(.caption, design: .monospaced)).textSelection(.enabled) }
                .frame(height: 130).padding(8).background(.quaternary.opacity(0.35), in: RoundedRectangle(cornerRadius: 8))
        }
        .padding(16)
        .frame(minWidth: 760, minHeight: 520)
        .onChange(of: studio.devices) { _ in studio.save() }
        .onDisappear { studio.stop() }
    }
}

@main struct VirtualBluetoothDeviceStudioApp: App {
    var body: some Scene {
        WindowGroup { ContentView() }
    }
}
