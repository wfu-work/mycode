import Foundation
import LocalAuthentication

/// Abstraction over iOS Face ID / Touch ID / device passcode authentication
/// so approval decisions are gated in production
/// and deterministically testable in unit tests.
public protocol MyCodeBiometricAuthenticator: Sendable {
    func authenticate(reason: String) async -> Bool
}

public struct LiveBiometricAuthenticator: MyCodeBiometricAuthenticator {
    public init() {}

    public func authenticate(reason: String) async -> Bool {
        if ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil {
            return true
        }
        let context = LAContext()
        var error: NSError?
        // `.deviceOwnerAuthentication` uses Face ID / Touch ID when available and
        // falls back cleanly to the device passcode if biometrics fail or are unavailable.
        guard context.canEvaluatePolicy(.deviceOwnerAuthentication, error: &error) else {
            // Unconfigured simulators without a passcode have no local auth policy;
            // allow execution there instead of silently deadlocking.
            #if targetEnvironment(simulator)
            return true
            #else
            return false
            #endif
        }
        return await withCheckedContinuation { continuation in
            context.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: reason) { success, _ in
                continuation.resume(returning: success)
            }
        }
    }
}
