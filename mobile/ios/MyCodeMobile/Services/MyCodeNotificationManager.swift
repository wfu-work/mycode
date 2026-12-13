import Foundation
import UserNotifications

/// Manages APNs registration and lock-screen interactive PreToolUse approval actions.
/// Mirrors `mycode serve`'s future APNs payload schema (`category: MYCODE_APPROVAL`).
@MainActor
public final class MyCodeNotificationManager: NSObject, UNUserNotificationCenterDelegate {
    public static let approvalCategoryID = "MYCODE_APPROVAL"
    public static let actionApproveID = "APPROVE_ONCE"
    public static let actionDenyID = "DENY_TOOL"

    public var onApprovalAction: ((String, ApprovalDecision) -> Void)?
    public var onOpenThread: ((String) -> Void)?
    public private(set) var apnsDeviceTokenHex: String?

    public func configureCategories(approveTitle: String = "Allow", denyTitle: String = "Deny") {
        let approve = UNNotificationAction(
            identifier: Self.actionApproveID,
            title: approveTitle,
            options: [.authenticationRequired]
        )
        let deny = UNNotificationAction(
            identifier: Self.actionDenyID,
            title: denyTitle,
            options: [.destructive]
        )
        let category = UNNotificationCategory(
            identifier: Self.approvalCategoryID,
            actions: [approve, deny],
            intentIdentifiers: [],
            options: [.customDismissAction]
        )
        let center = UNUserNotificationCenter.current()
        center.setNotificationCategories([category])
        center.delegate = self
    }

    public func requestAuthorization() async -> Bool {
        do {
            return try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .badge, .sound])
        } catch {
            return false
        }
    }

    public func didRegisterForRemoteNotifications(deviceToken: Data) {
        apnsDeviceTokenHex = deviceToken.map { String(format: "%02x", $0) }.joined()
    }

    /// Schedules a local approval notification matching the interactive lock-screen
    /// Allow/Deny schema (`MYCODE_APPROVAL`).
    public func schedulePreviewApprovalNotification(gate: ApprovalGate, delay: TimeInterval = 1.5) {
        let content = UNMutableNotificationContent()
        content.title = "\(gate.provider.displayName) · \(gate.toolName)"
        content.subtitle = "\(gate.repoName) · \(gate.branch)"
        content.body = "$ \(gate.command)"
        content.sound = .default
        content.categoryIdentifier = Self.approvalCategoryID
        content.userInfo = [
            "approval_id": gate.id,
            "thread_id": gate.threadID
        ]

        let trigger = UNTimeIntervalNotificationTrigger(timeInterval: max(0.2, delay), repeats: false)
        let request = UNNotificationRequest(identifier: "mycode-approval-\(gate.id)", content: content, trigger: trigger)
        UNUserNotificationCenter.current().add(request)
    }

    /// Schedules a local notification when an Agent finishes a turn or test notification is requested.
    public func scheduleThreadNotification(
        id: String,
        threadID: String?,
        title: String,
        subtitle: String = "",
        body: String,
        delay: TimeInterval = 0.2
    ) {
        let content = UNMutableNotificationContent()
        content.title = title
        if !subtitle.isEmpty {
            content.subtitle = subtitle
        }
        content.body = body
        content.sound = .default
        if let threadID {
            content.userInfo = ["thread_id": threadID]
        }

        let trigger = UNTimeIntervalNotificationTrigger(timeInterval: max(0.2, delay), repeats: false)
        let request = UNNotificationRequest(identifier: id, content: content, trigger: trigger)
        UNUserNotificationCenter.current().add(request)
    }

    nonisolated public func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions {
        [.banner, .sound]
    }

    nonisolated public func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse
    ) async {
        let userInfo = response.notification.request.content.userInfo
        let approvalID = userInfo["approval_id"] as? String
        let threadID = userInfo["thread_id"] as? String
        let actionID = response.actionIdentifier

        await MainActor.run {
            switch actionID {
            case Self.actionApproveID:
                if let approvalID {
                    self.onApprovalAction?(approvalID, .approved)
                }
            case Self.actionDenyID:
                if let approvalID {
                    self.onApprovalAction?(approvalID, .denied)
                }
            case UNNotificationDefaultActionIdentifier:
                if let threadID {
                    self.onOpenThread?(threadID)
                }
            default:
                break
            }
        }
    }
}
