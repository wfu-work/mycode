import AVFoundation
import Foundation
import Speech

struct OutEvent: Encodable {
    let type: String
    var text: String?
    var rms: Double?
    var code: String?
    var message: String?
    var supported: Bool?
    var on_device: Bool?
    var locale: String?
}

struct InCmd: Decodable {
    let cmd: String
}

let outputLock = NSLock()

func emit(_ ev: OutEvent) {
    outputLock.lock()
    defer { outputLock.unlock() }
    let enc = JSONEncoder()
    if let data = try? enc.encode(ev), let line = String(data: data, encoding: .utf8) {
        fputs(line + "\n", stdout)
        fflush(stdout)
    }
}

func emitError(code: String, message: String) {
    emit(OutEvent(type: "error", code: code, message: message))
}

func parseArgs() -> (locale: String, checkOnly: Bool, requireOnDevice: Bool) {
    let args = CommandLine.arguments
    var locale = "zh-CN"
    var checkOnly = false
    var requireOnDevice = false
    var i = 1
    while i < args.count {
        switch args[i] {
        case "--locale":
            if i + 1 < args.count {
                locale = args[i + 1]
                i += 1
            }
        case "--check":
            checkOnly = true
        case "--on-device":
            requireOnDevice = true
        default:
            break
        }
        i += 1
    }
    return (locale, checkOnly, requireOnDevice)
}

func resolveRecognizer(localeID: String) -> (SFSpeechRecognizer?, String) {
    if let rec = SFSpeechRecognizer(locale: Locale(identifier: localeID)) {
        return (rec, localeID)
    }
    let fallback = Locale.current.identifier
    if let rec = SFSpeechRecognizer(locale: Locale(identifier: fallback)) {
        return (rec, fallback)
    }
    return (SFSpeechRecognizer(), fallback)
}

final class SpeechController {
    private let localeID: String
    private let requireOnDevice: Bool
    private let audioEngine = AVAudioEngine()
    private var recognizer: SFSpeechRecognizer?
    private var request: SFSpeechAudioBufferRecognitionRequest?
    private var task: SFSpeechRecognitionTask?
    private let stateLock = NSLock()
    private var finished = false
    private var stopping = false
    private var cancelled = false
    private var lastText = ""
    private var lastLevelEmit = Date.distantPast

    init(localeID: String, requireOnDevice: Bool) {
        self.localeID = localeID
        self.requireOnDevice = requireOnDevice
    }

    func start() {
        requestPermissions { [weak self] ok in
            guard let self = self else { return }
            if !ok {
                exit(1)
            }
            DispatchQueue.main.async {
                self.beginRecognition()
            }
        }
    }

    private func requestPermissions(completion: @escaping (Bool) -> Void) {
        let micStatus = AVCaptureDevice.authorizationStatus(for: .audio)
        switch micStatus {
        case .denied, .restricted:
            emitError(code: "mic_denied", message: "Microphone permission denied")
            completion(false)
            return
        case .notDetermined:
            AVCaptureDevice.requestAccess(for: .audio) { granted in
                if !granted {
                    emitError(code: "mic_denied", message: "Microphone permission denied")
                    completion(false)
                    return
                }
                self.requestSpeechAuth(completion: completion)
            }
            return
        case .authorized:
            requestSpeechAuth(completion: completion)
        @unknown default:
            requestSpeechAuth(completion: completion)
        }
    }

    private func requestSpeechAuth(completion: @escaping (Bool) -> Void) {
        let authStatus = SFSpeechRecognizer.authorizationStatus()
        switch authStatus {
        case .authorized:
            completion(true)
        case .denied, .restricted:
            emitError(code: "speech_denied", message: "Speech recognition permission denied")
            completion(false)
        case .notDetermined:
            SFSpeechRecognizer.requestAuthorization { status in
                switch status {
                case .authorized:
                    completion(true)
                default:
                    emitError(code: "speech_denied", message: "Speech recognition permission denied")
                    completion(false)
                }
            }
        @unknown default:
            emitError(code: "speech_denied", message: "Speech recognition unavailable")
            completion(false)
        }
    }

    private func beginRecognition() {
        let (rec, resolvedLocale) = resolveRecognizer(localeID: localeID)
        guard let recognizer = rec else {
            emitError(code: "not_available", message: "Speech recognizer unavailable for locale \(localeID)")
            exit(1)
        }
        if !recognizer.isAvailable {
            emitError(code: "not_available", message: "Speech recognizer is currently unavailable")
            exit(1)
        }
        self.recognizer = recognizer

        let req = SFSpeechAudioBufferRecognitionRequest()
        req.shouldReportPartialResults = true
        if #available(macOS 13.0, *) {
            req.addsPunctuation = true
        }
        if requireOnDevice || recognizer.supportsOnDeviceRecognition {
            if recognizer.supportsOnDeviceRecognition {
                req.requiresOnDeviceRecognition = true
            }
        }
        self.request = req

        let inputNode = audioEngine.inputNode
        let format = inputNode.outputFormat(forBus: 0)
        if format.sampleRate <= 0 || format.channelCount == 0 {
            emitError(code: "no_mic", message: "No active audio input device detected")
            exit(1)
        }

        inputNode.installTap(onBus: 0, bufferSize: 1024, format: format) { [weak self] buffer, _ in
            guard let self = self else { return }
            req.append(buffer)
            self.emitAudioLevel(buffer: buffer)
        }

        audioEngine.prepare()
        do {
            try audioEngine.start()
        } catch {
            emitError(code: "audio_error", message: "Failed to start audio engine: \(error.localizedDescription)")
            exit(1)
        }

        emit(OutEvent(type: "ready", on_device: req.requiresOnDeviceRecognition, locale: resolvedLocale))
        startStdinWatcher()

        self.task = recognizer.recognitionTask(with: req) { [weak self] result, error in
            guard let self = self else { return }
            self.stateLock.lock()
            let isDone = self.finished
            let isCancelled = self.cancelled
            let isStopping = self.stopping
            self.stateLock.unlock()

            if isDone || isCancelled {
                return
            }

            if let res = result {
                let text = res.bestTranscription.formattedString.trimmingCharacters(in: .whitespacesAndNewlines)
                self.stateLock.lock()
                let changed = text != self.lastText
                if !text.isEmpty {
                    self.lastText = text
                }
                let finalAlready = self.finished
                self.stateLock.unlock()

                if res.isFinal {
                    self.finishWithFinal(text: text.isEmpty ? self.currentText() : text)
                    return
                }
                if !finalAlready && changed && !text.isEmpty {
                    emit(OutEvent(type: "partial", text: text))
                }
            }

            if let err = error {
                if isStopping {
                    self.finishWithFinal(text: self.currentText())
                    return
                }
                let nsErr = err as NSError
                // Apple Speech code 1110 = no speech detected; finish cleanly with empty or last text.
                if nsErr.code == 1110 || nsErr.code == 203 || nsErr.code == 216 {
                    self.finishWithFinal(text: self.currentText())
                    return
                }
                self.stopAudio()
                _ = self.markFinished()
                emitError(code: "recognition_error", message: err.localizedDescription)
                exit(1)
            }
        }
    }

    private func emitAudioLevel(buffer: AVAudioPCMBuffer) {
        let now = Date()
        if now.timeIntervalSince(lastLevelEmit) < 0.065 {
            return
        }
        guard let channelData = buffer.floatChannelData else { return }
        let frameCount = Int(buffer.frameLength)
        if frameCount <= 0 { return }
        let samples = channelData[0]
        var sumSq: Double = 0
        for i in 0..<frameCount {
            let v = Double(samples[i])
            sumSq += v * v
        }
        let rms = sqrt(sumSq / Double(frameCount))
        // Map typical voice RMS (0.004 .. 0.25) smoothly into 0.0 .. 1.0
        let scaled = min(1.0, max(0.0, pow(rms * 5.2, 0.65)))
        lastLevelEmit = now
        emit(OutEvent(type: "level", rms: (scaled * 1000).rounded() / 1000))
    }

    private func startStdinWatcher() {
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            while let line = readLine(strippingNewline: true) {
                guard let self = self else { return }
                let trimmed = line.trimmingCharacters(in: .whitespacesAndNewlines)
                if trimmed.isEmpty { continue }
                if let data = trimmed.data(using: .utf8),
                   let cmd = try? JSONDecoder().decode(InCmd.self, from: data) {
                    if cmd.cmd == "cancel" {
                        self.handleCancel()
                        return
                    }
                    if cmd.cmd == "stop" {
                        self.handleStop()
                        return
                    }
                }
            }
            // EOF on stdin -> graceful stop.
            self?.handleStop()
        }
    }

    private func currentText() -> String {
        stateLock.lock()
        defer { stateLock.unlock() }
        return lastText
    }

    private func markFinished() -> Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        if finished {
            return false
        }
        finished = true
        return true
    }

    private func stopAudio() {
        if audioEngine.isRunning {
            audioEngine.stop()
        }
        audioEngine.inputNode.removeTap(onBus: 0)
        request?.endAudio()
    }

    private func finishWithFinal(text: String) {
        if !markFinished() {
            return
        }
        stopAudio()
        emit(OutEvent(type: "final", text: text))
        exit(0)
    }

    private func handleStop() {
        stateLock.lock()
        if finished || stopping {
            stateLock.unlock()
            return
        }
        stopping = true
        stateLock.unlock()

        DispatchQueue.main.async { [weak self] in
            guard let self = self else { return }
            self.stopAudio()
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.9) { [weak self] in
                guard let self = self else { return }
                self.finishWithFinal(text: self.currentText())
            }
        }
    }

    private func handleCancel() {
        stateLock.lock()
        cancelled = true
        finished = true
        stateLock.unlock()
        DispatchQueue.main.async { [weak self] in
            guard let self = self else { return }
            self.stopAudio()
            self.task?.cancel()
            exit(0)
        }
    }
}

let parsed = parseArgs()
if parsed.checkOnly {
    let (rec, resolved) = resolveRecognizer(localeID: parsed.locale)
    let supported = rec != nil
    let onDev = rec?.supportsOnDeviceRecognition ?? false
    emit(OutEvent(type: "check", supported: supported, on_device: onDev, locale: resolved))
    exit(0)
}

signal(SIGTERM, SIG_IGN)
let termSrc = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
let controller = SpeechController(localeID: parsed.locale, requireOnDevice: parsed.requireOnDevice)
termSrc.setEventHandler {
    exit(0)
}
termSrc.resume()

controller.start()
RunLoop.main.run()
