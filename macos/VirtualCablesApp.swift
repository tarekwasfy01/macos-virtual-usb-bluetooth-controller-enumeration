import AppKit
import AVFoundation
import CoreBluetooth
import CoreAudio
import IOKit
import Darwin
import SwiftUI
import SystemExtensions

@_silgen_name("VSPCStart") private func VSPCStart(_ address: UnsafePointer<CChar>, _ busIDs: UnsafePointer<CChar>) -> UnsafeMutablePointer<CChar>?
@_silgen_name("VSPCStop") private func VSPCStop() -> UnsafeMutablePointer<CChar>?
@_silgen_name("VSPCSetLog") private func VSPCSetLog(_ path: UnsafePointer<CChar>) -> UnsafeMutablePointer<CChar>?
@_silgen_name("VSPCFree") private func VSPCFree(_ value: UnsafeMutablePointer<CChar>)

private enum AudioEngine {
    private struct Reply: Decodable { let error: String? }

    private static func check(_ pointer: UnsafeMutablePointer<CChar>?) throws {
        guard let pointer else {
            throw NSError(domain: "VirtualCables", code: 1, userInfo: [NSLocalizedDescriptionKey: "The USB host returned no response."])
        }
        defer { VSPCFree(pointer) }
        let reply = try JSONDecoder().decode(Reply.self, from: Data(String(cString: pointer).utf8))
        if let error = reply.error, !error.isEmpty {
            throw NSError(domain: "VirtualCables", code: 2, userInfo: [NSLocalizedDescriptionKey: error])
        }
    }

    static func stopImport() throws { try check(VSPCStop()) }

    static func attachController(_ address: String, log: URL) throws {
        try stopImport()
        try log.path.withCString { try check(VSPCSetLog($0)) }
        try address.withCString { host in
            try "1-1".withCString { ids in try check(VSPCStart(host, ids)) }
        }
    }
}

@main
struct VirtualCablesApp: App {
    @StateObject private var model = BluetoothOnlyCableModel()
    @StateObject private var bluetooth = BluetoothCableCoordinator()

    init() {
        if CommandLine.arguments.contains("--usb-host-enumeration-test") {
            let directory = URL(fileURLWithPath: "/private/tmp", isDirectory: true)
                .appendingPathComponent("vac-host-test-\(UUID().uuidString)", isDirectory: true)
            do {
                try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false,
                    attributes: [.posixPermissions: 0o700])
                try Data(#"{"count":1,"routes":[{"mode":"pair","inputs":[1],"outputs":[1],"active":0}]}"#.utf8)
                    .write(to: directory.appendingPathComponent("routes.json"))
                let server = try BluetoothCableRuntime.launchServer(count: 1, directory: directory)
                print("USB host enumeration test logs: \(directory.path)")
                fflush(stdout)
                Thread.sleep(forTimeInterval: 30)
                try? AudioEngine.stopImport()
                if server.isRunning { server.terminate() }
                server.waitUntilExit()
                exit(0)
            } catch {
                fputs("USB host enumeration test failed: \(error.localizedDescription)\n", stderr)
                exit(1)
            }
        }
        if CommandLine.arguments.contains("--bluetooth-controller-hold") {
            do {
                let arguments = CommandLine.arguments
                let index = arguments.firstIndex(of: "--bluetooth-controller-hold")!
                let count = index + 1 < arguments.count ? Int(arguments[index + 1]) ?? 1 : 1
                guard (1...32).contains(count) else { exit(64) }
                let (server, directory) = try BluetoothCableRuntime.start(count: count)
                do {
                    try BluetoothCableRuntime.waitForController(directory: directory)
                } catch {
                    try? BluetoothCableRuntime.stop(server)
                    throw error
                }
                // Bounded local diagnostic session. Connection and tone probes
                // are run separately by the interactive test runner.
                Thread.sleep(forTimeInterval: 90)
                try? BluetoothCableRuntime.stop(server)
                print("Bluetooth controller test ended: \(directory.path)")
                exit(0)
            } catch {
                fputs("Bluetooth controller test failed: \(error.localizedDescription)\n", stderr)
                exit(1)
            }
        }
        if let index = CommandLine.arguments.firstIndex(of: "--bluetooth-multi-smoke") {
            let count = index + 1 < CommandLine.arguments.count ? Int(CommandLine.arguments[index + 1]) ?? 2 : 2
            guard (1...32).contains(count) else { exit(64) }
            Task.detached {
                do {
                    let (server, directory) = try BluetoothCableRuntime.start(count: count)
                    defer { try? BluetoothCableRuntime.stop(server) }
                    try BluetoothCableRuntime.waitForController(directory: directory)
                    let cables = Array(1...count)
                    var routes: [Int: String] = [:]
                    for cable in cables {
                        do { try BluetoothCableRuntime.connect(cable: cable, directory: directory); routes[cable] = "PASS" }
                        catch { routes[cable] = "FAIL " + error.localizedDescription }
                    }
                    let audio = await BluetoothCableRuntime.runCables(cables.filter { routes[$0] == "PASS" }) { cable in
                        do { return "PASS " + (try BluetoothCableRuntime.smoke(cable: cable, directory: directory)) }
                        catch { return "FAIL " + error.localizedDescription }
                    }
                    for cable in cables { print("Cable \(cable) routes=\(routes[cable] ?? "missing") audio=\(audio[cable] ?? "not tested")") }
                    let passed = cables.allSatisfy { routes[$0] == "PASS" && audio[$0]?.hasPrefix("PASS ") == true }
                    print("Bluetooth smoke logs: \(directory.path)")
                    try? BluetoothCableRuntime.stop(server)
                    exit(passed ? 0 : 1)
                } catch {
                    fputs("BLUETOOTH MULTI SMOKE FAILED: \(error.localizedDescription)\n", stderr)
                    exit(1)
                }
            }
            dispatchMain()
        }
        if CommandLine.arguments.contains("--bluetooth-audio-smoke") {
            NSApplication.shared.setActivationPolicy(.accessory)
            Task { @MainActor in
                let permission = BluetoothPermission()
                permission.request()
                for _ in 0..<300 where CBManager.authorization == .notDetermined {
                    try? await Task.sleep(nanoseconds: 100_000_000)
                }
                guard CBManager.authorization == .allowedAlways else {
                    fputs("BLUETOOTH AUDIO SMOKE FAILED: Bluetooth permission unavailable (\(CBManager.authorization.rawValue)).\n", stderr)
                    exit(2)
                }
                var status: Int32 = 1
                do {
                    let (server, directory) = try await Task.detached {
                        try BluetoothCableRuntime.start(count: 1)
                    }.value
                    do {
                        try await Task.detached {
                            try BluetoothCableRuntime.waitForController(directory: directory)
                            try BluetoothCableRuntime.connect(cable: 1, directory: directory)
                        }.value
                        let report = try await Task.detached {
                            try BluetoothCableRuntime.smoke(cable: 1, directory: directory)
                        }.value
                        print("BLUETOOTH AUDIO SMOKE PASSED: \(report)")
                        status = 0
                    } catch {
                        fputs("BLUETOOTH AUDIO SMOKE FAILED: \(error.localizedDescription)\n", stderr)
                    }
                    try? BluetoothCableRuntime.stop(server)
                    print("Bluetooth smoke logs: \(directory.path)")
                } catch {
                    fputs("BLUETOOTH AUDIO SMOKE FAILED: \(error.localizedDescription)\n", stderr)
                }
                exit(status)
            }
            NSApplication.shared.run()
        }
    }

    var body: some Scene {
        WindowGroup {
            BluetoothOnlyContentView(model: model, bluetooth: bluetooth)
                .onReceive(NotificationCenter.default.publisher(for: NSApplication.willTerminateNotification)) { _ in bluetooth.terminateOnExit() }
                .navigationTitle("Virtual Cables")
                .frame(minWidth: 700, idealWidth: 820, minHeight: 340, idealHeight: 480)
        }
        .windowStyle(.titleBar)
        .windowResizability(.automatic)
        .defaultSize(width: 920, height: 472)
        .commands {
            CommandGroup(replacing: .help) {
                Button("Virtual Cables Manual") {
                    if let path = Bundle.main.path(forResource: "VirtualCablesManual", ofType: "md") {
                        NSWorkspace.shared.open(URL(fileURLWithPath: path))
                    }
                }
            }
        }
    }
}

private struct BluetoothRoute: Codable, Equatable, Sendable {
    var mode: String = "pair"
    var inputs: [Int]
    var outputs: [Int]
    var active: Int = 0

    static func pair(_ number: Int) -> Self {
        Self(inputs: [number], outputs: [number])
    }
}

private struct BluetoothRoutePlan: Codable {
    let count: Int
    let routes: [BluetoothRoute]
}

@MainActor
private final class BluetoothOnlyCableModel: ObservableObject {
    @Published private(set) var routes: [BluetoothRoute]
    var count: Int { routes.count }
    private let countKey = "virtualcables.bluetoothCableCount"
    private let routesKey = "virtualcables.bluetoothRoutes"

    init() {
        let defaults = UserDefaults.standard
        let count = min(32, max(0, defaults.object(forKey: countKey) != nil
            ? defaults.integer(forKey: countKey)
            : defaults.stringArray(forKey: "virtualcables.deviceNames")?.count ?? 1))
        if let data = defaults.data(forKey: routesKey),
           let saved = try? JSONDecoder().decode([BluetoothRoute].self, from: data),
           saved.count == count, saved.enumerated().allSatisfy({ Self.valid($0.element, count: count) }) {
            routes = saved
        } else {
            routes = (0..<count).map { .pair($0 + 1) }
        }
    }

    private static func valid(_ r: BluetoothRoute, count: Int) -> Bool {
        guard !r.inputs.isEmpty, !r.outputs.isEmpty,
              Set(r.inputs).count == r.inputs.count, Set(r.outputs).count == r.outputs.count,
              (r.inputs + r.outputs).allSatisfy({ (1...max(1, count)).contains($0) }) else { return false }
        switch r.mode {
        case "pair", "redirect": return r.inputs.count == 1 && r.outputs.count == 1
        case "split": return r.inputs.count == 1
        case "pair-split": return r.inputs.count == 1 && r.outputs.count >= 2
        case "merge", "join": return r.inputs.count >= 2 && r.outputs.count == 1
        case "switch": return r.inputs.count >= 2 && r.outputs.count == 1 && r.inputs.indices.contains(r.active)
        case "custom": return true
        default: return false
        }
    }

    private func save() {
        let defaults = UserDefaults.standard
        defaults.set(count, forKey: countKey)
        if let data = try? JSONEncoder().encode(routes) { defaults.set(data, forKey: routesKey) }
    }

    func add(_ amount: Int) {
        for _ in 0..<min(max(0, amount), 32 - count) { routes.append(.pair(count + 1)) }
        save()
    }

    func remove(at index: Int? = nil) {
        guard count > 0 else { return }
        let removed = index.flatMap { routes.indices.contains($0) ? $0 : nil } ?? (count - 1)
        routes.remove(at: removed)
        for i in routes.indices {
            var route = routes[i]
            let activePort = route.inputs.indices.contains(route.active) ? route.inputs[route.active] : nil
            func remap(_ ports: [Int]) -> [Int] {
                ports.filter { $0 != removed + 1 }.map { $0 > removed + 1 ? $0 - 1 : $0 }
            }
            route.inputs = remap(route.inputs)
            route.outputs = remap(route.outputs)
            if let activePort, activePort != removed + 1 {
                let mapped = activePort > removed + 1 ? activePort - 1 : activePort
                route.active = route.inputs.firstIndex(of: mapped) ?? 0
            } else { route.active = 0 }
            routes[i] = Self.valid(route, count: count) ? route : .pair(i + 1)
        }
        save()
    }

    func setMode(_ mode: String, at index: Int) {
        guard routes.indices.contains(index) else { return }
        let n = index + 1
        let other = n == 1 ? 2 : 1
        var route = BluetoothRoute.pair(n)
        route.mode = mode
        switch mode {
        case "pair-split": route.outputs = [n, other].sorted()
        case "merge", "join", "switch": route.inputs = [n, other].sorted()
        default: break
        }
        guard Self.valid(route, count: count) else { return }
        routes[index] = route
        save()
    }

    func togglePort(_ port: Int, input: Bool, at index: Int) {
        guard routes.indices.contains(index), (1...max(1, count)).contains(port) else { return }
        var route = routes[index]
        var ports = input ? route.inputs : route.outputs
        let multiple = input ? ["merge", "join", "switch", "custom"].contains(route.mode)
                             : ["split", "pair-split", "custom"].contains(route.mode)
        if multiple {
            if let i = ports.firstIndex(of: port) {
                guard ports.count > 1 else { return }
                if route.mode == "switch" && i == route.active { route.active = 0 }
                else if route.mode == "switch" && i < route.active { route.active -= 1 }
                ports.remove(at: i)
            } else {
                let selected = route.mode == "switch" ? ports[route.active] : nil
                ports.append(port)
                ports.sort()
                if let selected { route.active = ports.firstIndex(of: selected) ?? 0 }
            }
        } else { ports = [port] }
        if input { route.inputs = ports } else { route.outputs = ports }
        guard Self.valid(route, count: count) else { return }
        routes[index] = route
        save()
    }

    func setActive(_ port: Int, at index: Int) {
        guard routes.indices.contains(index), let active = routes[index].inputs.firstIndex(of: port) else { return }
        routes[index].active = active
        save()
    }
}

// Enumerate current Bluetooth Core Audio endpoints without opening any stream.
private struct BluetoothOnlyContentView: View {
    @ObservedObject var model: BluetoothOnlyCableModel
    @ObservedObject var bluetooth: BluetoothCableCoordinator
    @State private var handlingCLI = false
    @State private var selection: Int? = 0
    @State private var showLicenses = false
    @State private var audioReport = ""
    @State private var showAudioReport = false
    @State private var testingAudio = false
    private let modes = [("pair", "Pair"), ("pair-split", "Pair + split"), ("split", "Split"),
                         ("join", "Join"), ("merge", "Merge"), ("switch", "Switch"),
                         ("redirect", "Redirect"), ("custom", "Custom")]

    private func portMenu(_ ports: [Int], input: Bool, row: Int) -> some View {
        Menu {
            ForEach(0..<model.count, id: \.self) { i in
                Button {
                    selection = row
                    model.togglePort(i + 1, input: input, at: row)
                } label: {
                    let name = "Cable \(i + 1) \(input ? "Input" : "Output")"
                    if ports.contains(i + 1) { Label(name, systemImage: "checkmark") }
                    else { Text(name) }
                }
            }
        } label: {
            HStack(spacing: 7) {
                Image(systemName: "chevron.down").font(.system(size: 10, weight: .semibold))
                Text(ports.map { input ? "Cable \($0) Input" : "Cable \($0) Output" }.joined(separator: ", "))
                    .lineLimit(1).truncationMode(.tail)
                Image(systemName: "chevron.down").font(.system(size: 9, weight: .semibold))
            }
            .foregroundStyle(.primary)
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(Rectangle())
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Spacer()
                Button(bluetooth.usingBluetooth ? "Detach Bluetooth" : "Attach Bluetooth") {
                    Task { await bluetooth.switchTransport() }
                }
                .disabled(bluetooth.switchingTransport || model.count == 0)
                .help("Attach the virtual USB Bluetooth controller and connect its audio peers.")
                if bluetooth.permissionNeedsSettings {
                    Button("Bluetooth Settings") { bluetooth.openBluetoothSettings() }
                }
                Button {
                    model.add(1)
                    selection = model.count - 1
                } label: { Image(systemName: "plus").frame(width: 21) }
                .disabled(model.count >= 32)
                Button {
                    model.remove(at: selection)
                    selection = model.count == 0 ? nil : min(selection ?? 0, model.count - 1)
                } label: { Image(systemName: "minus").frame(width: 21) }
                .disabled(model.count == 0)
            }
            .buttonStyle(.bordered)
            .padding(.horizontal, 16).padding(.vertical, 12)

            HStack(spacing: 8) {
                Image(systemName: "speaker.wave.2")
                Text("EXPERIMENT · Virtual speaker playback is tested. HFP microphone audio is not working yet.")
                    .lineLimit(2)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .font(.system(size: 11, weight: .medium))
            .foregroundStyle(.secondary)
            .padding(.horizontal, 16).padding(.vertical, 8)
            .background(Color.orange.opacity(0.08))

            GeometryReader { geo in
                let cableWidth = max(105, geo.size.width * 0.19)
                let modeWidth = max(108, geo.size.width * 0.14)
                let portWidth = max(100, (geo.size.width - cableWidth - modeWidth - 32) / 2)
                VStack(spacing: 0) {
                    HStack(spacing: 0) {
                        Text("Cable").frame(width: cableWidth, alignment: .leading)
                        Text("Mode").frame(width: modeWidth, alignment: .leading)
                        Text("Inputs").frame(width: portWidth, alignment: .leading)
                        Text("Outputs").frame(width: portWidth, alignment: .leading)
                    }
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 16).frame(height: 28)
                    .background(Color(nsColor: .separatorColor).opacity(0.14))
                    ScrollView {
                        LazyVStack(spacing: 0) {
                            ForEach(Array(model.routes.enumerated()), id: \.offset) { index, route in
                                VStack(alignment: .leading, spacing: 3) {
                                    HStack(spacing: 0) {
                                        HStack(spacing: 7) {
                                            Circle().fill(Color.secondary.opacity(0.55)).frame(width: 7, height: 7)
                                            Text("Cable \(index + 1)").fontWeight(.semibold)
                                        }.frame(width: cableWidth, alignment: .leading)
                                        Picker("Mode", selection: Binding(
                                            get: { route.mode },
                                            set: { selection = index; model.setMode($0, at: index) }
                                        )) {
                                            ForEach(modes, id: \.0) { mode in
                                                Text(mode.1).tag(mode.0)
                                                    .disabled(model.count < 2 && ["pair-split", "merge", "join", "switch"].contains(mode.0))
                                            }
                                        }
                                        .labelsHidden().pickerStyle(.menu)
                                        .frame(width: modeWidth - 12, alignment: .leading)
                                        .padding(.trailing, 12)
                                        portMenu(route.inputs, input: true, row: index)
                                            .frame(width: portWidth, alignment: .leading)
                                        portMenu(route.outputs, input: false, row: index)
                                            .frame(width: portWidth, alignment: .leading)
                                    }
                                    if route.mode == "switch" {
                                        HStack {
                                            Text("Active input").font(.caption).foregroundStyle(.secondary)
                                            Picker("Active input", selection: Binding(
                                                get: { route.inputs[route.active] },
                                                set: { model.setActive($0, at: index) }
                                            )) {
                                                ForEach(route.inputs, id: \.self) { Text("Cable \($0) Input").tag($0) }
                                            }.labelsHidden().fixedSize()
                                        }.padding(.leading, cableWidth)
                                    }
                                }
                                .padding(.horizontal, 16).padding(.vertical, 7)
                                .frame(minHeight: 42, alignment: .leading)
                                .background(selection == index ? Color.accentColor.opacity(0.13) : Color.clear)
                                .contentShape(Rectangle())
                                .onTapGesture { selection = index }
                                Divider().opacity(0.45)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
            Divider()
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("\(model.count) cable(s) · \(bluetooth.message)")
                        .lineLimit(1).truncationMode(.tail)
                    Text(bluetooth.permissionStatus).lineLimit(1)
                }
                Spacer()
                Button("Licenses") { showLicenses = true }.buttonStyle(.plain)
            }
            .font(.system(size: 11)).foregroundStyle(.secondary)
            .padding(.horizontal, 16).frame(height: 46)
        }
        .background(Color(nsColor: .textBackgroundColor))
        .alert("Bluetooth audio test", isPresented: $showAudioReport) {
            Button("Done", role: .cancel) {}
        } message: {
            Text(audioReport)
        }
        .sheet(isPresented: $showLicenses) {
            VStack(alignment: .leading, spacing: 12) {
                Text("Licenses").font(.headline)
                ScrollView {
                    if let folder = Bundle.main.resourceURL?.appendingPathComponent("ThirdPartyLicenses"),
                       let files = try? FileManager.default.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil) {
                        Text(files.sorted { $0.lastPathComponent < $1.lastPathComponent }.compactMap {
                            try? String(contentsOf: $0, encoding: .utf8)
                        }.joined(separator: "\n\n")).textSelection(.enabled)
                    }
                }
                HStack { Spacer(); Button("Done") { showLicenses = false } }
            }.padding(20).frame(width: 520, height: 380)
        }
        .onAppear {
            bluetooth.update(routes: model.routes)
            Task { await bluetooth.prepareBluetoothPermission() }
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.didBecomeActiveNotification)) { _ in
            bluetooth.refreshBluetoothPermission()
        }
        .onChange(of: model.routes) { _, routes in bluetooth.update(routes: routes) }
        .onReceive(Timer.publish(every: 1, on: .main, in: .common).autoconnect()) { _ in
            if !handlingCLI { handleCLIRequest() }
        }
    }

    private func handleCLIRequest() {
        let files = FileManager.default
        guard let support = files.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else { return }
        let folder = support.appendingPathComponent("VirtualCablesBluetoothCLI", isDirectory: true)
        try? files.createDirectory(at: folder, withIntermediateDirectories: true)
        guard let entries = try? files.contentsOfDirectory(at: folder, includingPropertiesForKeys: nil),
              let request = entries.filter({ $0.pathExtension == "request" }).sorted(by: { $0.path < $1.path }).first else { return }
        handlingCLI = true
        Task {
            defer { try? files.removeItem(at: request); handlingCLI = false }
            let reply = request.deletingPathExtension().appendingPathExtension("reply")
            let command = (try? String(contentsOf: request, encoding: .utf8))?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            var result: [String: String] = [:]
            switch command {
            case "status":
                result = ["audio": bluetooth.message, "cables": String(model.count)]
            case "attach":
                if !bluetooth.usingBluetooth { await bluetooth.switchTransport() }
                result = ["status": bluetooth.message, "session": bluetooth.logPath]
                if !bluetooth.usingBluetooth { result["error"] = bluetooth.message }
            case "detach":
                if bluetooth.usingBluetooth { await bluetooth.switchTransport() }
                result = ["status": bluetooth.message]
            case "diagnose":
                result = bluetooth.diagnostics()
            case "logs":
                result = ["audio": bluetooth.logPath]
            case "test":
                let report = await bluetooth.smoke()
                result = ["audio": report]
                if !report.contains("PASS Input ") || report.contains("FAIL ") {
                    result["error"] = "Bluetooth audio test did not pass."
                }
            case "microphone":
                let allowed = await AVCaptureDevice.requestAccess(for: .audio)
                if !allowed, let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone") {
                    NSWorkspace.shared.open(url)
                }
                result = ["microphone": allowed ? "Authorized" : "Enable Virtual Cables in Microphone settings."]
            case "remove":
                if model.count == 0 { result = ["error": "No cables to remove."] }
                else { model.remove(); bluetooth.update(routes: model.routes); result = ["cables": String(model.count)] }
            default:
                if command.hasPrefix("add "), let count = Int(command.dropFirst(4)), (1...32).contains(count) {
                    model.add(count)
                    bluetooth.update(routes: model.routes)
                    result = ["cables": String(model.count)]
                } else { result = ["error": "Unknown command."] }
            }
            if let data = try? JSONSerialization.data(withJSONObject: result, options: [.prettyPrinted, .sortedKeys]) {
                try? data.write(to: reply, options: .atomic)
            }
        }
    }
}

@MainActor
private final class BluetoothPermission: NSObject, ObservableObject, CBCentralManagerDelegate {
    @Published private(set) var status = CBManager.authorization.rawValue
    private var central: CBCentralManager?
    private var observer: NSObjectProtocol?
    @Published private(set) var centralState: CBManagerState = .unknown

    override init() {
        super.init()
        observer = NotificationCenter.default.addObserver(forName: NSApplication.didBecomeActiveNotification,
            object: nil, queue: .main) { [weak self] _ in
                Task { @MainActor in self?.refresh() }
            }
    }

    func request() {
        if central == nil {
            central = CBCentralManager(delegate: self, queue: nil,
                options: [CBCentralManagerOptionShowPowerAlertKey: false])
        }
        refresh()
    }

    nonisolated func centralManagerDidUpdateState(_ central: CBCentralManager) {
        Task { @MainActor [weak self] in self?.refresh() }
    }
    private func refresh() {
        let current = CBManager.authorization.rawValue
        if status != current { status = current }
        if let central, centralState != central.state { centralState = central.state }
    }
}

private final class BluetoothCableConnectionKeeper: @unchecked Sendable {
    private let lock = NSLock()
    private var held: [String: Process] = [:]

    func isHeld(_ key: String) -> Bool {
        lock.lock(); defer { lock.unlock() }
        return held[key]?.isRunning == true
    }

    func retain(_ process: Process, for key: String) {
        lock.lock()
        let previous = held[key]
        held[key] = process
        lock.unlock()
        if let previous, previous !== process, previous.isRunning {
            previous.terminate()
        }
    }

    // A surviving helper does not prove that its Bluetooth audio endpoint
    // still exists. Drop only the affected peers before attempting to page
    // them again, otherwise connect() would reuse the stale helper forever.
    func release(cables: Set<Int>?) {
        lock.lock()
        let keys = held.keys.filter { key in
            guard let cables else { return true }
            guard let number = key.split(separator: "-").first.flatMap({ Int($0) }) else { return false }
            return cables.contains(number)
        }
        let processes = keys.compactMap { held.removeValue(forKey: $0) }
        lock.unlock()
        for process in processes where process.isRunning { process.terminate() }
    }

    var count: Int {
        lock.lock(); defer { lock.unlock() }
        return held.values.filter(\.isRunning).count
    }

    func stopAll() {
        lock.lock()
        let processes = Array(held.values)
        held.removeAll()
        lock.unlock()
        for process in processes where process.isRunning { process.terminate() }
        for process in processes where process.isRunning {
            let deadline = Date().addingTimeInterval(3)
            while process.isRunning && Date() < deadline { Thread.sleep(forTimeInterval: 0.05) }
        }
    }
}

private struct BluetoothCableProcesses {
    let server: Process
    let capture: URL
    let connections: BluetoothCableConnectionKeeper
}

private final class BluetoothCaptureProcessKeeper: @unchecked Sendable {
    static let shared = BluetoothCaptureProcessKeeper()
    private let lock = NSLock()
    private var processes: [String: Process] = [:]

    func retain(_ process: Process, for session: URL) {
        lock.lock(); defer { lock.unlock() }
        processes[session.path] = process
    }

    func release(_ session: URL) {
        lock.lock()
        let process = processes.removeValue(forKey: session.path)
        lock.unlock()
        guard let process, process.isRunning else { return }
        // The privileged broker owns the USB capture child. Ask it to clean
        // up and restore the controller before terminating the osascript
        // authorization client; killing only osascript would orphan the root
        // broker and leave the controller captured.
        FileManager.default.createFile(atPath: session.appendingPathComponent("release.request").path,
                                       contents: nil)
        let deadline = Date().addingTimeInterval(12)
        while process.isRunning && Date() < deadline { Thread.sleep(forTimeInterval: 0.05) }
        if process.isRunning { process.terminate() }
    }
}

// One virtual Bluetooth controller hosts all cable accessory pairs.
private enum BluetoothCableRuntime {
    // Let the OS allocate a loopback port, so an older instance cannot block startup.
    static let listenAddress = "127.0.0.1:0"
    static func helper(_ name: String) throws -> URL {
        let url = Bundle.main.bundleURL.appendingPathComponent("Contents/Helpers").appendingPathComponent(name)
        guard FileManager.default.isExecutableFile(atPath: url.path) else {
            throw NSError(domain: "BluetoothCables", code: 1, userInfo: [NSLocalizedDescriptionKey: "Missing bundled helper: \(name)"])
        }
        return url
    }

    static func audioDeviceCables(count: Int) -> Set<Int>? {
        guard count > 0 else { return [] }
        var address = AudioObjectPropertyAddress(mSelector: kAudioHardwarePropertyDevices,
            mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
        var size: UInt32 = 0
        guard AudioObjectGetPropertyDataSize(AudioObjectID(kAudioObjectSystemObject), &address, 0, nil, &size) == noErr,
              size % UInt32(MemoryLayout<AudioDeviceID>.size) == 0 else { return nil }
        guard size > 0 else { return [] }
        var devices = [AudioDeviceID](repeating: 0, count: Int(size) / MemoryLayout<AudioDeviceID>.size)
        let result = devices.withUnsafeMutableBufferPointer {
            AudioObjectGetPropertyData(AudioObjectID(kAudioObjectSystemObject), &address, 0, nil, &size, $0.baseAddress!)
        }
        guard result == noErr else { return nil }
        var uids = Set<String>()
        for device in devices {
            var property = AudioObjectPropertyAddress(mSelector: kAudioDevicePropertyDeviceUID,
                mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
            var value: Unmanaged<CFString>?
            var length = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
            guard AudioObjectGetPropertyData(device, &property, 0, nil, &length, &value) == noErr,
                  let value else { return nil }
            uids.insert((value.takeUnretainedValue() as String).uppercased())
        }
        var present = Set<Int>()
        for cable in 1...count {
            let base = 0x1100 + cable * 2
            let output = String(format: "02-00-00-CA-%02X-%02X:OUTPUT", (base >> 8) & 255, base & 255)
            let input = String(format: "02-00-00-CA-%02X-%02X:INPUT", ((base + 1) >> 8) & 255, (base + 1) & 255)
            if uids.contains(where: { $0.hasPrefix(output) }) && uids.contains(where: { $0.hasPrefix(input) }) {
                present.insert(cable)
            }
        }
        return present
    }

    static func writeRoutes(_ routes: [BluetoothRoute], directory: URL) throws {
        let plan = BluetoothRoutePlan(count: routes.count, routes: routes)
        let data = try JSONEncoder().encode(plan)
        try data.write(to: directory.appendingPathComponent("routes.json"), options: .atomic)
    }

    static func beginCapture() throws -> URL {
        // DeviceCapture terminates the Apple USB driver and is privileged on
        // macOS. Run the narrowly scoped capture broker through the standard
        // administrator authorization sheet; the broker keeps the capture
        // alive for this app session and restores the controller on release.
        let session = FileManager.default.temporaryDirectory
            .appendingPathComponent("virtual-cables-admin-" + UUID().uuidString.replacingOccurrences(of: "-", with: "_"),
                                   isDirectory: true)
        try FileManager.default.createDirectory(at: session, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
        let capture = try helper("IntelBluetoothCapture")
        let broker = Bundle.main.bundleURL.appendingPathComponent("Contents/Resources/BluetoothCaptureBroker.sh")
        guard FileManager.default.isReadableFile(atPath: broker.path) else {
            throw NSError(domain: "BluetoothCables", code: 11,
                          userInfo: [NSLocalizedDescriptionKey: "Missing Bluetooth capture authorization broker."])
        }
        func shellQuote(_ value: String) -> String {
            "'" + value.replacingOccurrences(of: "'", with: "'\\''") + "'"
        }
        let command = "/bin/bash \(shellQuote(broker.path)) \(shellQuote(session.path)) \(shellQuote(capture.path)) \(ProcessInfo.processInfo.processIdentifier)"
        let task = Process()
        task.executableURL = URL(fileURLWithPath: "/usr/bin/osascript")
        task.arguments = [
            "-e", "on run argv",
            "-e", "do shell script (item 1 of argv) with administrator privileges",
            "-e", "end run",
            command
        ]
        let log = try FileHandle(forWritingTo: createLog(session.appendingPathComponent("broker.log")))
        task.standardOutput = log
        task.standardError = log
        try task.run()
        BluetoothCaptureProcessKeeper.shared.retain(task, for: session)
        let deadline = Date().addingTimeInterval(120)
        while Date() < deadline {
            let text = (try? String(contentsOf: session.appendingPathComponent("capture.log"), encoding: .utf8)) ?? ""
            if text.contains("Capture opened.") {
                return session
            }
            if !task.isRunning { break }
            Thread.sleep(forTimeInterval: 0.25)
        }
        let captureLog = (try? String(contentsOf: session.appendingPathComponent("capture.log"), encoding: .utf8)) ?? ""
        let brokerLog = (try? String(contentsOf: session.appendingPathComponent("broker.log"), encoding: .utf8)) ?? ""
        let authorizationTimedOut = task.isRunning && Date() >= deadline
        releaseCapture(session)
        let captureDetail = captureLog.trimmingCharacters(in: .whitespacesAndNewlines)
        let brokerDetail = brokerLog.trimmingCharacters(in: .whitespacesAndNewlines)
        let detail = !captureDetail.isEmpty ? captureDetail
            : (!brokerDetail.isEmpty ? brokerDetail : (authorizationTimedOut
                ? "USB authorization timed out after 120 seconds. Retry Attach Bluetooth to show the macOS authorization prompt."
                : "The authorization process exited before the USB capture helper started."))
        throw NSError(domain: "BluetoothCables", code: 10, userInfo: [NSLocalizedDescriptionKey: "\(detail) Logs: \(session.path)"])
    }

    private static func createLog(_ url: URL) throws -> URL {
        FileManager.default.createFile(atPath: url.path, contents: nil)
        return url
    }

    static func releaseCapture(_ session: URL) {
        FileManager.default.createFile(atPath: session.appendingPathComponent("release.request").path, contents: nil)
        BluetoothCaptureProcessKeeper.shared.release(session)
    }

    static func restartBluetooth(_ session: URL) {
        let requestURL = session.appendingPathComponent("restart.request")
        let logURL = session.appendingPathComponent("restart.log")
        FileManager.default.createFile(atPath: requestURL.path, contents: nil)
        let deadline = Date().addingTimeInterval(8)
        while !FileManager.default.fileExists(atPath: logURL.path) && Date() < deadline {
            Thread.sleep(forTimeInterval: 0.1)
        }
        if !FileManager.default.fileExists(atPath: logURL.path) {
            try? Data("privileged broker did not acknowledge the bluetoothd restart request; continuing.\n".utf8)
                .write(to: logURL, options: .atomic)
        }
    }

    static func start(count: Int, routes: [BluetoothRoute]? = nil) throws -> (BluetoothCableProcesses, URL) {
        guard (1...32).contains(count) else { throw NSError(domain: "BluetoothCables", code: 2) }
        guard #available(macOS 14.2, *) else {
            throw NSError(domain: "BluetoothCables", code: 8, userInfo: [NSLocalizedDescriptionKey: "Cable inputs require macOS 14.2 or newer."])
        }
        let capture = try beginCapture()
        var keepCapture = false
        defer { if !keepCapture { releaseCapture(capture) } }
        let base = try FileManager.default.url(for: .cachesDirectory, in: .userDomainMask,
                                                appropriateFor: nil, create: true)
            .appendingPathComponent("BluetoothCableSessions", isDirectory: true)
            .appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: base, withIntermediateDirectories: true,
                                                attributes: [.posixPermissions: 0o700])
        try writeRoutes(routes ?? (0..<count).map { .pair($0 + 1) }, directory: base)
        do {
            let process = try launchServer(count: count, directory: base)
            restartBluetooth(capture)
            keepCapture = true
            return (BluetoothCableProcesses(server: process, capture: capture,
                connections: BluetoothCableConnectionKeeper()), base)
        } catch {
            try? AudioEngine.stopImport()
            throw error
        }
    }

    // Reuse the existing privileged capture when only the user-space server
    // has failed. No Bluetooth daemon restart or new authorization is needed.
    static func launchServer(count: Int, directory base: URL) throws -> Process {
        let log = base.appendingPathComponent("server.log")
        if !FileManager.default.fileExists(atPath: log.path) {
            FileManager.default.createFile(atPath: log.path, contents: nil)
        }
        let handle = try FileHandle(forWritingTo: log)
        try handle.seekToEnd()
        let marker = "\n--- Bluetooth server start \(Date()) ---\n"
        try handle.write(contentsOf: Data(marker.utf8))
        let process = Process()
        process.executableURL = try helper("BluetoothCableServer")
        let usbSpeed = ProcessInfo.processInfo.environment["VCOM_USBIP_HIGH_SPEED_EXPERIMENT"] == "1" ? "high" : "full"
        process.arguments = ["--listen", listenAddress, "--owner-pid", String(ProcessInfo.processInfo.processIdentifier), "--console", "--usb-speed", usbSpeed,
            "--cable-monitor-window-seconds", "5",
            "--output", base.appendingPathComponent("audio").path,
            "--intel-reference-descriptors-test-profile", "--intel-hci-response-test-profile",
            "--usb-internal-bt-product-name-test-profile", "--intel-usb-bulk-alt-test-profile",
            "--audio-only", "--audio-cable-pairs", String(count),
            "--cable-routes-file", base.appendingPathComponent("routes.json").path]
        if CommandLine.arguments.contains("--bluetooth-audio-smoke") {
            process.arguments?.append("--verbose")
        }
        if CommandLine.arguments.contains("--bluetooth-sco-tone-test") {
            process.arguments?.append("--sco-input-test-tone")
        }
        // Offer the standard optional Bulk Serialization alternate. The
        // controller uses it only after the host selects interface 0 alt 1.
        if CommandLine.arguments.contains("--bluetooth-bulk-only-experiment") {
            process.arguments?.append("--usb-experiment-bulk-only")
        }
        if CommandLine.arguments.contains("--bluetooth-sco-bulk-endpoint-experiment") {
            process.arguments?.append("--usb-diagnostic-sco-as-bulk")
        }
        if CommandLine.arguments.contains("--bluetooth-hold-sco-alt-experiment") {
            process.arguments?.append("--usb-experiment-hold-sco-alt")
        }
        if CommandLine.arguments.contains("--bluetooth-controller-hold") &&
            CommandLine.arguments.contains("--bluetooth-sco-tone-test") {
            process.arguments?.append("--sco-input-test-tone")
        }
        process.standardOutput = handle
        process.standardError = handle
        let logOffset = (try? handle.offset()) ?? 0
        try process.run()
        do {
            var address: String?
            // Allow the emulator to publish its USB/IP listener.
            for _ in 0..<600 {
                if !process.isRunning { break }
                let reader = try? FileHandle(forReadingFrom: log)
                try? reader?.seek(toOffset: logOffset)
                let bytes = reader?.readDataToEndOfFile() ?? Data()
                try? reader?.close()
                let text = String(decoding: bytes, as: UTF8.self)
                if let line = text.split(separator: "\n").first(where: { $0.contains("USB/IP 1.1.1 listening on 127.0.0.1:") }),
                   let endpoint = line.components(separatedBy: "USB/IP 1.1.1 listening on ").last,
                   let port = UInt16(endpoint.split(separator: ":").last ?? ""), port > 0 {
                    address = "127.0.0.1:\(port)"
                    break
                }
                Thread.sleep(forTimeInterval: 0.1)
            }
            guard let address else {
                throw NSError(domain: "BluetoothCables", code: 3, userInfo: [NSLocalizedDescriptionKey: "Bluetooth server did not start. Log: \(log.path)"])
            }
            try AudioEngine.attachController(address, log: base.appendingPathComponent("usb-host.log"))
            return process
        } catch {
            if process.isRunning { process.terminate() }
            throw error
        }
    }


    static func waitForController(directory: URL) throws {
        let marker = directory.appendingPathComponent("audio/controller-hci-ready")
        let deadline = Date().addingTimeInterval(20)
        while Date() < deadline {
            if Task.isCancelled { throw CancellationError() }
            if FileManager.default.fileExists(atPath: marker.path) {
                // HCI completion precedes bluetoothd's CoreBluetooth readiness.
                // Allow the selection pass to settle before paging audio peers.
                Thread.sleep(forTimeInterval: 8)
                return
            }
            Thread.sleep(forTimeInterval: 0.25)
        }
        throw NSError(domain: "BluetoothCables", code: 6, userInfo: [NSLocalizedDescriptionKey:
            "No complete HCI initialization was observed on the virtual controller. Logs: \(directory.path)"])
    }

    static func connect(cable: Int, directory: URL,
                        keeping connections: BluetoothCableConnectionKeeper? = nil) throws {
        let executable = try helper("BluetoothCableConnect")
        let base = 0x1100 + cable * 2
        let peers = [(1, "--select-input", "Output"), (0, "--select-output", "Input")]
        for (offset, direction, suffix) in peers {
            let key = "\(cable)-\(suffix)"
            if connections?.isHeld(key) == true { continue }
            let value = base + offset
            let address = String(format: "02:00:00:CA:%02X:%02X", (value >> 8) & 255, value & 255)
            var connected = false
            for attempt in 1...3 {
                try Task.checkCancellation()
                let log = directory.appendingPathComponent("cable-\(cable)-\(suffix)-\(attempt).log")
                FileManager.default.createFile(atPath: log.path, contents: nil)
                let handle = try FileHandle(forWritingTo: log)
                defer { try? handle.close() }
                let process = Process()
                process.executableURL = executable
                process.arguments = ["--verify-only", "--pair-after-connect", direction,
                    "Cable \(cable) \(suffix)", address]
                if connections != nil { process.arguments?.append("--hold-connection") }
                process.standardOutput = handle
                process.standardError = handle
                try process.run()
                let deadline = Date().addingTimeInterval(40)
                var heldReady = false
                while process.isRunning && Date() < deadline && !Task.isCancelled {
                    if connections != nil,
                       let text = try? String(contentsOf: log, encoding: .utf8),
                       text.contains("CONNECTION held open=yes") {
                        heldReady = true
                        connections?.retain(process, for: key)
                        break
                    }
                    Thread.sleep(forTimeInterval: 0.1)
                }
                if heldReady {
                    connected = true
                    break
                } else if process.isRunning {
                    process.terminate()
                    process.waitUntilExit()
                } else if process.terminationStatus == 0 {
                    connected = true
                    break
                }
                if attempt < 3 { Thread.sleep(forTimeInterval: 2) }
            }
            try Task.checkCancellation()
            guard connected else {
                throw NSError(domain: "BluetoothCables", code: 4, userInfo: [NSLocalizedDescriptionKey:
                    "Cable \(cable) \(suffix) did not connect after three attempts · logs: \(directory.path)"])
            }
        }
    }

    // Keep Bluetooth discovery and audio I/O bounded while allowing several
    // independent cable pairs to progress together.
    static func runCables(_ cables: [Int], operation: @escaping @Sendable (Int) -> String) async -> [Int: String] {
        await withTaskGroup(of: (Int, String).self) { group in
            var next = 0
            var results: [Int: String] = [:]
            func enqueue() {
                guard next < cables.count, !Task.isCancelled else { return }
                let cable = cables[next]
                next += 1
                group.addTask { (cable, operation(cable)) }
            }
            for _ in 0..<min(3, cables.count) { enqueue() }
            while let (cable, result) = await group.next() {
                results[cable] = result
                enqueue()
            }
            return results
        }
    }

    static func smoke(cable: Int, outputCable: Int? = nil, directory: URL) throws -> String {
        if Task.isCancelled { throw CancellationError() }
        let base = 0x1100 + cable * 2
        let output = String(format: "02-00-00-CA-%02X-%02X", (base >> 8) & 255, base & 255)
        let destination = outputCable ?? cable
        let inputAddress = 0x1100 + destination * 2 + 1
        let input = String(format: "02-00-00-CA-%02X-%02X", (inputAddress >> 8) & 255, inputAddress & 255)
        let log = directory.appendingPathComponent("cable-\(cable)-to-\(destination)-smoke.log")
        FileManager.default.createFile(atPath: log.path, contents: nil)
        let handle = try FileHandle(forWritingTo: log)
        defer { try? handle.close() }
        let process = Process()
        process.executableURL = try helper("BluetoothCableProbe")
        // Distinct tones reveal cross-wiring when several cables are tested.
        let inputToken = input
        process.arguments = [output, inputToken, String(440 + (cable - 1) * 37)]
        if CommandLine.arguments.contains("--bluetooth-hfp-input-only-experiment") {
            process.arguments?.append("--input-only")
        }
        process.standardOutput = handle
        process.standardError = handle
        try process.run()
        let deadline = Date().addingTimeInterval(20)
        while process.isRunning && Date() < deadline && !Task.isCancelled {
            Thread.sleep(forTimeInterval: 0.1)
        }
        let interrupted = process.isRunning
        if interrupted {
            process.terminate()
            let graceDeadline = Date().addingTimeInterval(2)
            while process.isRunning && Date() < graceDeadline {
                Thread.sleep(forTimeInterval: 0.05)
            }
            if process.isRunning { _ = Darwin.kill(process.processIdentifier, SIGKILL) }
        }
        if Task.isCancelled { throw CancellationError() }
        let report = (try? String(contentsOf: log, encoding: .utf8))?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if interrupted {
            throw NSError(domain: "BluetoothCables", code: 8, userInfo: [NSLocalizedDescriptionKey:
                "Audio probe timed out. Last stage: \(report.suffix(300))"])
        }
        guard process.terminationStatus == 0 else {
            throw NSError(domain: "BluetoothCables", code: 7, userInfo: [NSLocalizedDescriptionKey:
                report.isEmpty ? "Audio probe timed out." : report])
        }
        return report
    }

    // Analyze the most recent decoded PCM written by this session. These are
    // transport-level measurements, not measurements of a physical microphone.
    static func quality(cable: Int, directory: URL) -> String {
        let base = directory.appendingPathComponent("audio/Cable-\(cable)")
        let output = base.appendingPathComponent("Output")
        let files = (try? FileManager.default.contentsOfDirectory(at: output, includingPropertiesForKeys: [.contentModificationDateKey])) ?? []
        let decoded = files.filter { $0.lastPathComponent.hasPrefix("a2dp-decoded-") && $0.pathExtension == "wav" }
            .sorted { (($0.lastPathComponent) < ($1.lastPathComponent)) }.last
        let sco = base.appendingPathComponent("Input/Received-SCO-PCM.wav")
        func measure(_ url: URL?) -> String {
            guard let url, let handle = try? FileHandle(forReadingFrom: url) else { return "No PCM received" }
            defer { try? handle.close() }
            guard let header = try? handle.read(upToCount: 44), header.count == 44,
                  String(decoding: header[0..<4], as: UTF8.self) == "RIFF",
                  String(decoding: header[8..<12], as: UTF8.self) == "WAVE",
                  header[20] == 1, header[21] == 0, header[34] == 16, header[35] == 0,
                  String(decoding: header[36..<40], as: UTF8.self) == "data",
                  let size = try? handle.seekToEnd(), size >= 46 else { return "No valid PCM" }
            let bytes = min(size - 44, 384_000) & ~UInt64(1)
            do {
                try handle.seek(toOffset: size - bytes)
                guard let data = try handle.read(upToCount: Int(bytes)), data.count >= 2 else { return "No PCM received" }
                var energy = 0.0, peak = 0, clipped = 0, count = 0
                for i in stride(from: 0, to: data.count - 1, by: 2) {
                    let sample = Int(Int16(bitPattern: UInt16(data[i]) | UInt16(data[i+1]) << 8))
                    energy += Double(sample) * Double(sample)
                    peak = max(peak, abs(sample))
                    if abs(sample) >= 32760 { clipped += 1 }
                    count += 1
                }
                let rms = sqrt(energy / Double(count))
                let level = rms > 0 ? String(format: "%.1f dBFS", 20 * log10(rms / 32768)) : "silence"
                return String(format: "RMS %@ · peak %.1f%% · clipped %.3f%%", level, Double(peak) / 327.68, 100 * Double(clipped) / Double(count))
            } catch { return "PCM read failed" }
        }
        return "A2DP  \(measure(decoded))\nSCO  \(measure(sco))"
    }

    static func stop(_ processes: BluetoothCableProcesses?) throws {
        guard let processes else { return }
        defer { releaseCapture(processes.capture) }
        processes.connections.stopAll()
        try? AudioEngine.stopImport()
        for process in [processes.server] {
            if process.isRunning {
                process.terminate()
                let deadline = Date().addingTimeInterval(5)
                while process.isRunning && Date() < deadline { Thread.sleep(forTimeInterval: 0.05) }
            }
        }
    }
}

@MainActor
private final class BluetoothCableCoordinator: ObservableObject {
    @Published private(set) var message = "Bluetooth detached · select Attach Bluetooth"
    private var desiredRoutes: [BluetoothRoute] = []
    private let bluetoothSession = LegacyBluetoothCableSession()
    private let bluetoothPermission = BluetoothPermission()

    func report(_ detail: String) { message = detail }

    @Published private(set) var permissionNeedsSettings = false
    @Published private(set) var permissionStatus = "Bluetooth permission checking…"
    private var permissionCheckStarted = false
    private var sessionMonitor: Task<Void, Never>?
    @Published private(set) var devicesLost = false
    @Published private(set) var usingBluetooth = false
    @Published private(set) var switchingTransport = false

    var logPath: String { bluetoothSession.logPath }

    func openBluetoothSettings() {
        if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy_Bluetooth") {
            NSWorkspace.shared.open(url)
        }
    }

    func refreshBluetoothPermission() {
        switch CBManager.authorization {
        case .allowedAlways:
            permissionStatus = "Bluetooth permission granted"
            permissionNeedsSettings = false
        case .denied:
            permissionStatus = "Bluetooth permission denied · open Settings"
            permissionNeedsSettings = true
        case .restricted:
            permissionStatus = "Bluetooth permission restricted"
            permissionNeedsSettings = true
        case .notDetermined:
            permissionStatus = "Bluetooth permission not yet determined"
        @unknown default:
            permissionStatus = "Unknown Bluetooth permission state"
            permissionNeedsSettings = true
        }
    }

    func prepareBluetoothPermission() async {
        guard !permissionCheckStarted else { return }
        permissionCheckStarted = true
        _ = await requestBluetoothPermission()
    }

    private func requestBluetoothPermission() async -> Bool {
        // Initialize CoreBluetooth in the host app even when the cached
        // authorization is denied. This also exposes the manager state.
        bluetoothPermission.request()
        for _ in 0..<300 {
            if Task.isCancelled { return false }
            refreshBluetoothPermission()
            let authorization = CBManager.authorization
            if authorization == .allowedAlways {
                if bluetoothPermission.centralState == .poweredOff {
                    permissionStatus = "Bluetooth is switched off in System Settings"
                    permissionNeedsSettings = true
                    return false
                }
                return true
            }
            if authorization == .denied || authorization == .restricted {
                permissionNeedsSettings = true
                return false
            }
            permissionStatus = "Waiting for macOS Bluetooth permission…"
            try? await Task.sleep(nanoseconds: 100_000_000)
        }
        permissionStatus = "No Bluetooth permission response · check Settings"
        permissionNeedsSettings = true
        return false
    }

    // Only attach after the user explicitly selects the USB transport.
    // The controller can interact with kernel USB drivers.
    func switchTransport() async {
        guard !switchingTransport else { return }
        switchingTransport = true
        defer { switchingTransport = false }
        let routes = desiredRoutes
        if usingBluetooth {
            sessionMonitor?.cancel()
            sessionMonitor = nil
            devicesLost = false
            await bluetoothSession.shutdown()
            usingBluetooth = false
            message = "Bluetooth detached · select Attach Bluetooth"
            return
        }
        guard !routes.isEmpty else { return }
        let bluetoothAllowed = await requestBluetoothPermission()
        guard !desiredRoutes.isEmpty else { return }
        guard bluetoothAllowed else {
            usingBluetooth = false
            message = "Bluetooth was not attached. " + permissionStatus
            return
        }
        usingBluetooth = true
        bluetoothSession.update(routes: desiredRoutes)
        message = "Attaching virtual USB Bluetooth…"
        for _ in 0..<240 {
            if Task.isCancelled { break }
            message = bluetoothSession.message
            if bluetoothSession.isConnected {
                // Opening and closing a hands-free input stream changes the
                // Bluetooth voice transport. Leave streams to client apps and
                // run the active probe only when Test Audio is selected.
                message = "Bluetooth connected · audio unverified"
                monitorSession()
                return
            }
            if bluetoothSession.hasStartupFailure { break }
            try? await Task.sleep(nanoseconds: 1_000_000_000)
        }
        let reason = message
        await bluetoothSession.shutdown()
        usingBluetooth = false
        update(routes: desiredRoutes)
        message = "USB Bluetooth unavailable · \(reason)"
    }

    private func monitorSession() {
        sessionMonitor?.cancel()
        sessionMonitor = Task { [weak self] in
            guard let self else { return }
            var missingChecks: [Int: Int] = [:]
            try? await Task.sleep(nanoseconds: 10_000_000_000)
            while !Task.isCancelled && self.usingBluetooth {
                if self.bluetoothSession.sessionEnded {
                    let detail = self.bluetoothSession.message
                    await self.bluetoothSession.shutdown()
                    self.usingBluetooth = false
                    self.devicesLost = false
                    self.message = detail
                    return
                }
                if self.bluetoothSession.isConnected {
                    if !self.devicesLost,
                       let detail = Self.scoTransportWarning(directory: URL(fileURLWithPath: self.logPath)) {
                        self.message = detail
                    }
                    let count = self.desiredRoutes.count
                    guard count > 0 else {
                        try? await Task.sleep(nanoseconds: 2_000_000_000)
                        continue
                    }
                    let present = await Task.detached { BluetoothCableRuntime.audioDeviceCables(count: count) }.value
                    // A Core Audio query error is not proof that devices
                    // disappeared. Leave reconnect counters and route state
                    // untouched until we get a complete inventory.
                    guard let present else {
                        try? await Task.sleep(nanoseconds: 2_000_000_000)
                        continue
                    }
                    let expected = Set(1...count)
                    for cable in expected {
                        missingChecks[cable] = present.contains(cable) ? 0 : (missingChecks[cable] ?? 0) + 1
                    }
                    let lost = Set(expected.filter { (missingChecks[$0] ?? 0) >= 3 })
                    if present == expected && self.devicesLost {
                        self.devicesLost = false
                        self.message = "Bluetooth devices reconnected · audio unverified"
                    } else if !lost.isEmpty {
                        self.devicesLost = true
                        self.message = "Bluetooth cable(s) \(lost.sorted()) disappeared · reconnecting"
                        self.bluetoothSession.requestReconnect(missing: lost)
                        for cable in lost { missingChecks[cable] = 0 }
                    }
                }
                try? await Task.sleep(nanoseconds: 2_000_000_000)
            }
        }
    }

    // Read a bounded tail: verbose diagnostic sessions can produce large logs.
    // A closed alternate with no ISO requests is direct evidence of a blocked
    // transport, even when Bluetooth pairing and HFP signalling succeeded.
    private static func scoTransportWarning(directory: URL) -> String? {
        guard let file = try? FileHandle(forReadingFrom: directory.appendingPathComponent("server.log")) else { return nil }
        defer { try? file.close() }
        guard let end = try? file.seekToEnd() else { return nil }
        try? file.seek(toOffset: end > 65536 ? end - 65536 : 0)
        let lines = String(decoding: file.readDataToEndOfFile(), as: UTF8.self).components(separatedBy: .newlines)
        guard let closed = lines.lastIndex(where: { $0.contains("USB SCO alternate closed:") }),
              lines[closed].contains("iso_in_requests=0"), lines[closed].contains("iso_out_requests=0") else { return nil }
        let later = lines.dropFirst(closed + 1)
        guard !later.contains(where: { $0.contains("USB SCO first isochronous") ||
            $0.contains("HFP bulk SCO IN first transfer completed") }) else { return nil }
        return "Bluetooth verbunden · HFP-Audiotransport nicht geöffnet"
    }

    func retryDevices() {
        guard usingBluetooth, devicesLost else { return }
        devicesLost = false
        bluetoothSession.requestReconnect()
        message = "Reconnecting Bluetooth audio devices…"
        monitorSession()
        Task { [weak self] in
            guard let self else { return }
            for _ in 0..<120 {
                if !self.usingBluetooth || self.devicesLost { return }
                if self.bluetoothSession.isConnected {
                    self.message = "Bluetooth connected · audio unverified"
                    return
                }
                try? await Task.sleep(nanoseconds: 1_000_000_000)
            }
            self.message = "Reconnect timed out · \(self.bluetoothSession.message)"
        }
    }

    func update(routes: [BluetoothRoute]) {
        desiredRoutes = routes
        if usingBluetooth { bluetoothSession.update(routes: routes) }
    }

    func diagnostics() -> [String: String] {
        let root = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first!
            .appendingPathComponent("BluetoothCableSessions", isDirectory: true)
        let recent = (try? FileManager.default.contentsOfDirectory(at: root, includingPropertiesForKeys: [.contentModificationDateKey]))?
            .sorted {
                let left = (try? $0.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
                let right = (try? $1.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
                return left > right
            }.first
        var result = ["status": message, "permission": permissionStatus,
                      "attached": String(usingBluetooth), "cables": String(desiredRoutes.count),
                      "held_bluetooth_connections": String(bluetoothSession.heldConnectionCount)]
        guard let session = recent else { return result }
        result["session"] = session.path
        result["hci_ready"] = String(FileManager.default.fileExists(atPath: session.appendingPathComponent("audio/controller-hci-ready").path))
        let log = (try? String(contentsOf: session.appendingPathComponent("server.log"), encoding: .utf8)) ?? ""
        for (key, marker) in [("imported", "1-1 imported by"), ("hfp", "service-level connection established"),
                              ("a2dp", "signal=0x06"), ("sco", "SCO[" )] {
            result[key] = String(log.contains(marker))
        }
        let serverLines = log.components(separatedBy: .newlines)
        let scoINSubmits = serverLines.filter {
            $0.contains("USB SUBMIT") && $0.contains("endpoint=0x83")
        }.count
        let scoOUTSubmits = serverLines.filter {
            $0.contains("USB SUBMIT") && $0.contains("endpoint=0x03")
        }.count
        result["usbip_sco_in_submits"] = String(scoINSubmits)
        result["usbip_sco_out_submits"] = String(scoOUTSubmits)
        let bulkSelected = serverLines.contains {
            $0.contains("USB SET_INTERFACE") && $0.contains("interface=0") &&
            $0.contains("requestedAlt=1") && $0.contains("status=0") &&
            $0.contains("bulkSerialized=true")
        }
        let bulkSCOIn = log.contains("HFP bulk SCO IN first transfer completed")
        result["bulk_sco_queued"] = String(log.contains("HFP bulk SCO IN first packet queued"))
        let bulkSCOOut = log.contains("HFP bulk SCO OUT first packet")
        result["bulk_selected"] = String(bulkSelected)
        result["bulk_sco_device_to_host"] = String(bulkSCOIn)
        result["bulk_sco_host_to_device"] = String(bulkSCOOut)
        let bulkOnly = log.contains("EXPERIMENT: SCO streaming alternates removed")
        if bulkOnly && log.contains("Cable SCO[") && !bulkSelected {
            result["transport_boundary"] = "host_did_not_select_bulk_serialization"
        } else if bulkSelected && (!bulkSCOIn || !bulkSCOOut) {
            result["transport_boundary"] = "bulk_selected_but_sco_direction_missing"
        } else if bulkSelected {
            result["transport_boundary"] = "bulk_sco_transport_observed_check_audio_probe"
        }
        if let latestSLC = serverLines.lastIndex(where: { $0.contains("service-level connection established") }) {
            let latestAttempt = serverLines.dropFirst(latestSLC + 1)
            let hciSetup = latestAttempt.contains {
                $0.contains("HFP HCI setup") || $0.contains("Setup Synchronous Connection")
            }
            let scoComplete = latestAttempt.contains { $0.contains("Cable SCO[") && $0.contains("established") }
            let attemptBulkSelected = latestAttempt.contains {
                $0.contains("USB SET_INTERFACE") && $0.contains("interface=0") &&
                $0.contains("requestedAlt=1") && $0.contains("status=0") &&
                $0.contains("bulkSerialized=true")
            }
            let attemptBulkIn = latestAttempt.contains { $0.contains("HFP bulk SCO IN first transfer completed") }
            let attemptBulkOut = latestAttempt.contains { $0.contains("HFP bulk SCO OUT first packet") }
            let attemptIsoIn = latestAttempt.contains { $0.contains("USB SCO first isochronous IN request") }
            let attemptIsoOut = latestAttempt.contains { $0.contains("USB SCO first isochronous OUT request") }
            let attemptScoINSubmits = latestAttempt.filter {
                $0.contains("USB SUBMIT") && $0.contains("endpoint=0x83")
            }.count
            let attemptScoOUTSubmits = latestAttempt.filter {
                $0.contains("USB SUBMIT") && $0.contains("endpoint=0x03")
            }.count
            let attemptBoundary: String
            if !hciSetup {
                attemptBoundary = "hfp_slc_without_synchronous_setup"
            } else if !scoComplete {
                attemptBoundary = "synchronous_setup_without_completion"
            } else if bulkOnly && !attemptBulkSelected {
                attemptBoundary = "host_did_not_select_bulk_serialization"
            } else if attemptBulkSelected && !attemptBulkIn && !attemptBulkOut {
                attemptBoundary = "bulk_selected_but_sco_packets_not_observed"
            } else if attemptBulkSelected && !attemptBulkIn {
                attemptBoundary = "bulk_sco_device_to_host_not_observed"
            } else if attemptBulkSelected && !attemptBulkOut {
                attemptBoundary = "bulk_sco_host_to_device_not_observed"
            } else if bulkOnly {
                attemptBoundary = "bulk_sco_transport_observed_verify_pcm"
            } else if !attemptIsoIn && !attemptIsoOut && attemptScoINSubmits == 0 && attemptScoOUTSubmits == 0 {
                attemptBoundary = "sco_link_up_but_host_requested_no_sco_usb_transfers"
            } else if !attemptIsoIn && !attemptIsoOut {
                attemptBoundary = "usb_iso_transfer_not_observed"
            } else if !attemptIsoIn || !attemptIsoOut {
                attemptBoundary = "one_usb_iso_direction_not_observed"
            } else {
                attemptBoundary = "transport_observed_verify_pcm"
            }
            result["latest_hfp_attempt_boundary"] = attemptBoundary
            result["latest_hfp_attempt_hci_setup"] = String(hciSetup)
            result["latest_hfp_attempt_sco_complete"] = String(scoComplete)
        } else {
            result["latest_hfp_attempt_boundary"] = "rfcomm_service_connection_not_observed"
        }
        let files = (try? FileManager.default.contentsOfDirectory(at: session, includingPropertiesForKeys: nil)) ?? []
        result["logs"] = files.filter { $0.pathExtension == "log" }.map(\.lastPathComponent).sorted().joined(separator: ", ")
        let probeLogs = files.filter {
            $0.lastPathComponent.hasPrefix("cable-") && $0.lastPathComponent.hasSuffix("-smoke.log")
        }.sorted {
            let left = (try? $0.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
            let right = (try? $1.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
            return left < right
        }
        if let probeLog = probeLogs.last,
           let text = try? String(contentsOf: probeLog, encoding: .utf8),
           let line = text.split(whereSeparator: \.isNewline).last(where: { $0.first == "{" }),
           let data = String(line).data(using: .utf8),
           let probe = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
            result["audio_probe_passed"] = String(describing: probe["passed"] ?? "unknown")
            result["audio_probe_peak"] = String(describing: probe["peak"] ?? "unknown")
            result["audio_probe_rms_dbfs"] = String(describing: probe["rms_dbfs"] ?? "unknown")
            result["audio_probe_tone_fraction"] = String(describing: probe["tone_fraction"] ?? "unknown")
        }
        return result
    }

    func smoke() async -> String {
        guard usingBluetooth else { return "Bluetooth detached · select Attach Bluetooth" }
        return await bluetoothSession.smoke()
    }

    func terminateOnExit() {
        bluetoothSession.terminateOnExit()
    }
}

@MainActor
private final class LegacyBluetoothCableSession: ObservableObject {
    @Published private(set) var message = "Bluetooth waiting for cables"
    private var processes: BluetoothCableProcesses?
    private var desiredCount = 0
    private var desiredRoutes: [BluetoothRoute] = []
    private var activeCount = 0
    private var directory: URL?
    private var connected = false
    private(set) var sessionEnded = false
    private var connectedCables = Set<Int>()
    private var worker: Task<Void, Never>?

    func update(routes: [BluetoothRoute]) {
        desiredRoutes = routes
        desiredCount = routes.count
        if let directory, activeCount > 0, desiredCount > 0 {
            do {
                try BluetoothCableRuntime.writeRoutes(routes, directory: directory)
                // The server expands its peer list in place. Keep existing
                // connections and connect only newly added cable pairs.
                activeCount = desiredCount
                connectedCables = connectedCables.filter { $0 <= desiredCount }
                connected = connectedCables.count == desiredCount
            }
            catch { message = "Could not update routing: \(error.localizedDescription)" }
        }
        guard worker == nil else { return }
        worker = Task { await reconcile() }
    }

    func requestReconnect(missing: Set<Int>? = nil) {
        processes?.connections.release(cables: missing)
        connected = false
        if let missing { connectedCables.subtract(missing) }
        else { connectedCables.removeAll() }
        message = "Reconnecting Bluetooth audio devices…"
    }

    var logPath: String { directory?.path ?? "No Bluetooth session" }
    var isConnected: Bool { connected }
    var hasStartupFailure: Bool { activeCount == 0 && message.contains("failed") }
    var heldConnectionCount: Int { processes?.connections.count ?? 0 }

    func shutdown() async {
        let oldWorker = worker
        oldWorker?.cancel()
        await oldWorker?.value
        let old = processes
        processes = nil; activeCount = 0; directory = nil
        connected = false; connectedCables.removeAll()
        sessionEnded = false
        desiredCount = 0; desiredRoutes = []
        await Task.detached {
            try? BluetoothCableRuntime.stop(old)
        }.value
    }

    func smoke() async -> String {
        guard connected, let directory else { return "Bluetooth audio is not connected. Logs: \(logPath)" }
        guard await AVCaptureDevice.requestAccess(for: .audio) else {
            return "Microphone permission denied. Enable this app in System Settings → Privacy & Security → Microphone, then retry Test Audio."
        }
        let count = activeCount
        // Build the same directed graph as the PCM router, including the
        // retained native pair for Pair + Split.
        var sources: [Int: Set<Int>] = [:]
        for (index, route) in desiredRoutes.enumerated() {
            let inputs = route.mode == "switch" ? [route.inputs[route.active]] : route.inputs
            for output in route.outputs { sources[output, default: []].formUnion(inputs) }
            if route.mode == "pair-split" { sources[index + 1, default: []].insert(index + 1) }
        }
        let graph = sources
        let results = await Task.detached {
            await BluetoothCableRuntime.runCables(Array(1...count)) { destination in
                guard let inputs = graph[destination], !inputs.isEmpty else { return "FAIL No routed input" }
                var reports: [String] = []
                for source in inputs.sorted() {
                    do {
                        let report = try BluetoothCableRuntime.smoke(cable: source, outputCable: destination, directory: directory)
                        reports.append("PASS Input \(source) → \(report)")
                    } catch { reports.append("FAIL Input \(source) → \(error.localizedDescription)") }
                }
                return reports.joined(separator: " | ")
            }
        }.value
        var report = (1...count).map { "Cable \($0) · \(results[$0] ?? "FAIL Not tested")" }.joined(separator: "\n")
        if report.contains("FAIL") {
            if let log = try? String(contentsOf: directory.appendingPathComponent("server.log"), encoding: .utf8) {
                let lines = log.components(separatedBy: .newlines)
                if let latestSLC = lines.lastIndex(where: { $0.contains("service-level connection established") }) {
                    let latestAttempt = lines.dropFirst(latestSLC + 1)
                    let scoComplete = latestAttempt.contains { $0.contains("Cable SCO[") && $0.contains("established") }
                    let bulkSelected = latestAttempt.contains {
                        $0.contains("USB SET_INTERFACE") && $0.contains("interface=0") &&
                        $0.contains("requestedAlt=1") && $0.contains("status=0") &&
                        $0.contains("bulkSerialized=true")
                    }
                    if log.contains("EXPERIMENT: SCO streaming alternates removed"), scoComplete, !bulkSelected {
                        report += "\nHFP transport blocked: macOS did not select USB interface 0 alternate 1 (Bulk Serialization)."
                    }
                }
                if let closed = lines.last(where: { $0.contains("USB SCO alternate closed:") }) {
                    report += "\n" + closed
                }
            }
        }
        return report
    }

    private func reconcile() async {
        defer { worker = nil }
        var serverRetryDelay: UInt64 = 2
        while !Task.isCancelled {
            if desiredCount > 0 && CBManager.authorization != .allowedAlways {
                message = CBManager.authorization == .denied
                    ? "Attaching USB controller · Bluetooth permission denied for peer links"
                    : "Attaching USB controller · waiting for Bluetooth permission for peer links…"
            }
            if let current = processes,
               FileManager.default.fileExists(atPath: current.capture.appendingPathComponent("capture.ended").path) {
                await Task.detached { try? BluetoothCableRuntime.stop(current) }.value
                processes = nil
                connected = false
                connectedCables.removeAll()
                activeCount = 0
                sessionEnded = true
                message = "USB capture ended · controller released · logs: \(current.capture.path)"
                return
            }
            if let current = processes, !current.server.isRunning,
               let directory, activeCount == desiredCount, activeCount > 0 {
                connected = false
                connectedCables.removeAll()
                message = "Bluetooth server stopped · restoring session with USB capture retained…"
                let count = activeCount
                let result = await Task.detached { Result {
                    try BluetoothCableRuntime.launchServer(count: count, directory: directory)
                } }.value
                switch result {
                case .success(let server):
                    processes = BluetoothCableProcesses(server: server, capture: current.capture,
                        connections: current.connections)
                    serverRetryDelay = 2
                case .failure(let error):
                    message = "Server recovery failed · retrying: \(error.localizedDescription)"
                    try? await Task.sleep(nanoseconds: serverRetryDelay * 1_000_000_000)
                    serverRetryDelay = min(serverRetryDelay * 2, 30)
                    continue
                }
            }
            if activeCount != desiredCount {
                let old = processes
                processes = nil
                activeCount = 0
                directory = nil
                connected = false
                connectedCables.removeAll()
                await Task.detached { try? BluetoothCableRuntime.stop(old) }.value
                let requested = desiredCount
                if requested == 0 { message = "Bluetooth idle"; return }
                message = "Starting Bluetooth for \(requested) cable(s)…"
                let routes = desiredRoutes
                let result = await Task.detached { Result { try BluetoothCableRuntime.start(count: requested, routes: routes) } }.value
                switch result {
                case .success(let session):
                    processes = session.0
                    directory = session.1
                    activeCount = requested
                    if desiredCount == requested { try? BluetoothCableRuntime.writeRoutes(desiredRoutes, directory: session.1) }
                    if Task.isCancelled || desiredCount != requested { continue }
                case .failure(let error):
                    message = "Bluetooth startup failed: \(error.localizedDescription)"
                    // A failed privileged capture must not repeatedly prompt
                    // for administrator credentials in the background.
                    if desiredCount == requested { return }
                }
            }
            if activeCount > 0, activeCount == desiredCount, !connected, let directory {
                let requested = activeCount
                let connectionKeeper = processes?.connections
                let pending = (1...requested).filter { !connectedCables.contains($0) }
                message = "Waiting for macOS Bluetooth initialization…"
                let result = await Task.detached { () -> ([Int: String], String) in
                    do {
                        try BluetoothCableRuntime.waitForController(directory: directory)
                        let bluetoothAllowed = await MainActor.run { CBManager.authorization == .allowedAlways }
                        guard bluetoothAllowed else {
                            return ([:], "USB controller imported; Bluetooth permission is required for peer links")
                        }
                        await MainActor.run { self.message = "Connecting Bluetooth audio routes…" }
                        var results: [Int: String] = [:]
                        for cable in pending {
                            do {
                                try BluetoothCableRuntime.connect(cable: cable, directory: directory,
                                    keeping: connectionKeeper)
                                results[cable] = "connected"
                            }
                            catch { results[cable] = error.localizedDescription }
                        }
                        return (results, results.sorted { $0.key < $1.key }.first { $0.value != "connected" }?.value ?? "Bluetooth routes connected")
                    } catch {
                        let progress = directory.appendingPathComponent("audio/hci-progress.json")
                        let details = (try? Data(contentsOf: progress)).flatMap {
                            try? JSONSerialization.jsonObject(with: $0) as? [String: Any]
                        }
                        let message: String
                        if let details, let opcode = details["last_new_opcode"] as? String {
                            message = "HCI initialization incomplete after \(opcode) · logs: \(directory.path)"
                        } else {
                            message = "USB imported, but macOS has not sent HCI commands · logs: \(directory.path)"
                        }
                        return ([:], message)
                    }
                }.value
                if desiredCount == requested {
                    for (cable, status) in result.0 where status == "connected" {
                        connectedCables.insert(cable)
                    }
                    connected = connectedCables.count == requested
                    message = connected ? "Bluetooth audio connected" : result.1
                    if !connected {
                        try? await Task.sleep(nanoseconds: 3_000_000_000)
                    }
                }
            }
            // Keep the worker alive for changes and retry failed initialization
            // without repeatedly restarting an already attached controller.
            for _ in 0..<5 {
                if Task.isCancelled || desiredCount != activeCount ||
                    (activeCount > 0 && !connected) || processes?.server.isRunning == false { break }
                try? await Task.sleep(nanoseconds: 1_000_000_000)
            }
            if activeCount == 0 && desiredCount > 0 {
                try? await Task.sleep(nanoseconds: 5_000_000_000)
            }
        }
    }

    func terminateOnExit() {
        worker?.cancel()
        try? BluetoothCableRuntime.stop(processes)
        processes = nil
    }
}
