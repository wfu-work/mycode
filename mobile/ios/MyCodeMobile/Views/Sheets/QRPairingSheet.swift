import AVFoundation
import SwiftUI

private enum PairTab: String, CaseIterable, Identifiable {
    case manual
    case scan

    var id: String { rawValue }
    func localizedTitle(_ l10n: MyCodeL10n) -> String {
        switch self {
        case .manual: l10n.t("pair.tabManual")
        case .scan: l10n.t("pair.tabScan")
        }
    }
}

/// LAN host pairing sheet supporting both direct IP + 8-char code entry and live
/// camera QR scanning (`mycode://pair?host=...&code=...`).
public struct QRPairingSheet: View {
    @Bindable var store: MyCodeStore
    @Environment(\.dismiss) private var dismiss
    @Environment(\.mycodePalette) private var pal
    @Environment(\.mycodeL10n) private var l10n

    @State private var mode: PairTab = .manual
    @State private var hostInput: String = ""
    @State private var codeInput: String = ""
    @State private var scanDown = false

    public init(store: MyCodeStore) {
        self.store = store
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            HStack {
                Text(l10n.t("pair.title"))
                    .font(.system(size: 17.5, weight: .bold))
                    .foregroundStyle(pal.text)
                Spacer()
                Button { dismiss() } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(pal.textSecondary)
                        .frame(width: 30, height: 30)
                        .background(Circle().fill(pal.surfaceMuted))
                }
                .buttonStyle(.plain)
            }

            MyCodeSegmented(options: PairTab.allCases, selection: $mode) { $0.localizedTitle(l10n) }

            if mode == .manual {
                manualForm
            } else {
                scannerView
            }

            if let err = store.pairingErrorMessage {
                HStack(spacing: 6) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 12))
                    Text(err)
                        .font(.system(size: 12))
                }
                .foregroundStyle(pal.danger)
                .padding(.horizontal, 12)
                .padding(.vertical, 9)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(
                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                        .fill(pal.dangerBg)
                )
            }

            Spacer(minLength: 4)

            if mode == .manual {
                MyCodePrimaryButton(store.isPairingInProgress ? l10n.t("pair.pairing") : l10n.t("pair.connect"), minHeight: 48) {
                    let h = hostInput
                    let c = codeInput
                    Task {
                        await store.pairWithLANHost(rawHost: h, code: c)
                    }
                }
                .disabled(store.isPairingInProgress || hostInput.trimmingCharacters(in: .whitespaces).isEmpty || codeInput.trimmingCharacters(in: .whitespaces).isEmpty)
                .opacity((store.isPairingInProgress || hostInput.trimmingCharacters(in: .whitespaces).isEmpty || codeInput.trimmingCharacters(in: .whitespaces).isEmpty) ? 0.45 : 1)
            }
        }
        .padding(.horizontal, 18)
        .padding(.top, 20)
        .padding(.bottom, 16)
        .background(pal.surface.ignoresSafeArea())
        .onAppear {
            store.pairingErrorMessage = nil
        }
    }

    private var manualForm: some View {
        VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 6) {
                Text(l10n.t("pair.hostLabel"))
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                TextField("http://192.168.1.10:8420", text: $hostInput)
                    .font(.system(size: 13.5, design: .monospaced))
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.URL)
                    .foregroundStyle(pal.text)
                    .padding(.horizontal, 13)
                    .frame(height: 44)
                    .background(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(pal.background)
                            .overlay(
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .strokeBorder(pal.border, lineWidth: 1)
                            )
                    )
            }

            VStack(alignment: .leading, spacing: 6) {
                Text(l10n.t("pair.codeLabel"))
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(pal.textMuted)
                TextField(l10n.t("pair.codePlaceholder"), text: $codeInput)
                    .font(.system(size: 14, weight: .semibold, design: .monospaced))
                    .textInputAutocapitalization(.characters)
                    .autocorrectionDisabled()
                    .foregroundStyle(pal.text)
                    .padding(.horizontal, 13)
                    .frame(height: 44)
                    .background(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(pal.background)
                            .overlay(
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .strokeBorder(pal.border, lineWidth: 1)
                            )
                    )
            }

            Text(l10n.t("pair.manualHint"))
                .font(.system(size: 11.5))
                .foregroundStyle(pal.textMuted)
                .lineSpacing(3)
        }
    }

    private var scannerView: some View {
        let outerSize: CGFloat = 264
        let reticleSize: CGFloat = 200

        return VStack(spacing: 12) {
            ZStack {
                #if targetEnvironment(simulator)
                RoundedRectangle(cornerRadius: 24, style: .continuous)
                    .fill(
                        RadialGradient(
                            colors: [Color(hex: 0x1D212B), Color(hex: 0x0B0D12)],
                            center: .center,
                            startRadius: 10,
                            endRadius: 150
                        )
                    )
                VStack(spacing: 6) {
                    Image(systemName: "camera.viewfinder")
                        .font(.system(size: 28, weight: .light))
                        .foregroundStyle(.white.opacity(0.6))
                    Text(l10n.t("pair.simNoCamera"))
                        .font(.system(size: 11.5))
                        .foregroundStyle(.white.opacity(0.75))
                }
                #else
                LiveCameraQRScanner { payload in
                    guard store.showQRPairingSheet, !store.isPairingInProgress else { return }
                    await store.pairHost(qrPayload: payload)
                }
                .clipShape(RoundedRectangle(cornerRadius: 24, style: .continuous))
                #endif

                // Subtle dimmed surround framing the 1:1 square QR scan window.
                QRViewfinderMask(cutoutSize: reticleSize, cornerRadius: 16)
                    .fill(Color.black.opacity(0.34), style: FillStyle(eoFill: true))
                    .allowsHitTesting(false)

                QRCornerBrackets(cornerRadius: 16, armLength: 24)
                    .stroke(.white.opacity(0.92), style: StrokeStyle(lineWidth: 2.5, lineCap: .round, lineJoin: .round))
                    .frame(width: reticleSize, height: reticleSize)
                    .allowsHitTesting(false)

                Rectangle()
                    .fill(
                        LinearGradient(
                            colors: [.clear, Color(hex: 0x34D399), .clear],
                            startPoint: .leading,
                            endPoint: .trailing
                        )
                    )
                    .frame(width: reticleSize - 24, height: 2)
                    .shadow(color: Color(hex: 0x34D399), radius: 6)
                    .offset(y: scanDown ? (reticleSize / 2 - 18) : -(reticleSize / 2 - 18))
                    .allowsHitTesting(false)
                    .onAppear {
                        scanDown = false
                        withAnimation(.easeInOut(duration: 2.1).repeatForever(autoreverses: true)) {
                            scanDown = true
                        }
                    }
                    .onDisappear {
                        scanDown = false
                    }
            }
            .frame(width: outerSize, height: outerSize)
            .clipShape(RoundedRectangle(cornerRadius: 24, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 24, style: .continuous)
                    .strokeBorder(pal.border, lineWidth: 1)
            )

            Text(l10n.t("pair.scanHint"))
                .font(.system(size: 11.5))
                .foregroundStyle(pal.textMuted)
                .multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
    }
}

/// Even-odd mask that softly dims the camera feed outside the centered square QR zone.
private struct QRViewfinderMask: Shape {
    let cutoutSize: CGFloat
    let cornerRadius: CGFloat

    func path(in rect: CGRect) -> Path {
        var path = Path()
        path.addRect(rect)
        let cutout = CGRect(
            x: rect.midX - cutoutSize / 2,
            y: rect.midY - cutoutSize / 2,
            width: cutoutSize,
            height: cutoutSize
        )
        path.addRoundedRect(in: cutout, cornerSize: CGSize(width: cornerRadius, height: cornerRadius))
        return path
    }
}

/// Four rounded L-shaped viewfinder corner brackets for a square QR reticle.
private struct QRCornerBrackets: Shape {
    let cornerRadius: CGFloat
    let armLength: CGFloat

    func path(in rect: CGRect) -> Path {
        let r = min(cornerRadius, rect.width / 4, rect.height / 4)
        let a = max(armLength, r + 4)
        var path = Path()

        // Top-left
        path.move(to: CGPoint(x: rect.minX, y: rect.minY + a))
        path.addLine(to: CGPoint(x: rect.minX, y: rect.minY + r))
        path.addArc(
            center: CGPoint(x: rect.minX + r, y: rect.minY + r),
            radius: r,
            startAngle: .degrees(180),
            endAngle: .degrees(270),
            clockwise: false
        )
        path.addLine(to: CGPoint(x: rect.minX + a, y: rect.minY))

        // Top-right
        path.move(to: CGPoint(x: rect.maxX - a, y: rect.minY))
        path.addLine(to: CGPoint(x: rect.maxX - r, y: rect.minY))
        path.addArc(
            center: CGPoint(x: rect.maxX - r, y: rect.minY + r),
            radius: r,
            startAngle: .degrees(270),
            endAngle: .degrees(0),
            clockwise: false
        )
        path.addLine(to: CGPoint(x: rect.maxX, y: rect.minY + a))

        // Bottom-right
        path.move(to: CGPoint(x: rect.maxX, y: rect.maxY - a))
        path.addLine(to: CGPoint(x: rect.maxX, y: rect.maxY - r))
        path.addArc(
            center: CGPoint(x: rect.maxX - r, y: rect.maxY - r),
            radius: r,
            startAngle: .degrees(0),
            endAngle: .degrees(90),
            clockwise: false
        )
        path.addLine(to: CGPoint(x: rect.maxX - a, y: rect.maxY))

        // Bottom-left
        path.move(to: CGPoint(x: rect.minX + a, y: rect.maxY))
        path.addLine(to: CGPoint(x: rect.minX + r, y: rect.maxY))
        path.addArc(
            center: CGPoint(x: rect.minX + r, y: rect.maxY - r),
            radius: r,
            startAngle: .degrees(90),
            endAngle: .degrees(180),
            clockwise: false
        )
        path.addLine(to: CGPoint(x: rect.minX, y: rect.maxY - a))

        return path
    }
}

struct QRScanGate {
    private var isPairing = false
    private var lastPayload: String?
    private var lastSeen: TimeInterval = 0

    mutating func begin(_ payload: String, at now: TimeInterval) -> Bool {
        if payload == lastPayload {
            let stillVisible = now - lastSeen < 1
            lastSeen = now
            // A code held in front of the camera must not keep retrying.
            if stillVisible { return false }
        }
        guard !isPairing else { return false }
        isPairing = true
        lastPayload = payload
        lastSeen = now
        return true
    }

    mutating func finish() {
        isPairing = false
    }
}

#if !targetEnvironment(simulator)
private struct LiveCameraQRScanner: UIViewControllerRepresentable {
    let onScanned: (String) async -> Void

    func makeUIViewController(context: Context) -> ScannerVC {
        let vc = ScannerVC()
        vc.onScanned = onScanned
        return vc
    }

    func updateUIViewController(_ uiViewController: ScannerVC, context: Context) {
        uiViewController.onScanned = onScanned
    }

    final class ScannerVC: UIViewController, @preconcurrency AVCaptureMetadataOutputObjectsDelegate {
        var onScanned: ((String) async -> Void)?
        private let session = AVCaptureSession()
        private var previewLayer: AVCaptureVideoPreviewLayer?
        private var scan = QRScanGate()

        override func viewDidLoad() {
            super.viewDidLoad()
            view.backgroundColor = .black
            guard let device = AVCaptureDevice.default(for: .video),
                  let input = try? AVCaptureDeviceInput(device: device),
                  session.canAddInput(input) else { return }
            session.addInput(input)

            let output = AVCaptureMetadataOutput()
            guard session.canAddOutput(output) else { return }
            session.addOutput(output)
            output.setMetadataObjectsDelegate(self, queue: .main)
            output.metadataObjectTypes = [.qr]

            let preview = AVCaptureVideoPreviewLayer(session: session)
            preview.videoGravity = .resizeAspectFill
            preview.frame = view.bounds
            view.layer.addSublayer(preview)
            previewLayer = preview

            session.startRunning()
        }

        override func viewDidLayoutSubviews() {
            super.viewDidLayoutSubviews()
            previewLayer?.frame = view.bounds
        }

        override func viewWillDisappear(_ animated: Bool) {
            super.viewWillDisappear(animated)
            session.stopRunning()
        }

        func metadataOutput(
            _ output: AVCaptureMetadataOutput,
            didOutput metadataObjects: [AVMetadataObject],
            from connection: AVCaptureConnection
        ) {
            guard let obj = metadataObjects.first as? AVMetadataMachineReadableCodeObject,
                  let raw = obj.stringValue,
                  raw.hasPrefix("mycode://pair"),
                  scan.begin(raw, at: ProcessInfo.processInfo.systemUptime) else { return }
            MyCodeHaptics.notify(.success)
            Task {
                defer { scan.finish() }
                await onScanned?(raw)
            }
        }
    }
}
#endif
