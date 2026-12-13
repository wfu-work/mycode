import ActivityKit
import Foundation

public struct LiveActivitySnapshot: Equatable, Sendable {
    public let id: String
    public let attributes: MyCodeLiveActivityAttributes
    public let isAlive: Bool

    public init(id: String, attributes: MyCodeLiveActivityAttributes, isAlive: Bool) {
        self.id = id
        self.attributes = attributes
        self.isAlive = isAlive
    }
}

public protocol MyCodeLiveActivityDriver: Sendable {
    func areActivitiesEnabled() -> Bool
    func currentActivities() -> [LiveActivitySnapshot]
    func request(attributes: MyCodeLiveActivityAttributes, state: MyCodeLiveActivityAttributes.ContentState) throws -> String
    func update(id: String, state: MyCodeLiveActivityAttributes.ContentState) async
    func endAll() async
}

public struct ActivityKitLiveActivityDriver: MyCodeLiveActivityDriver {
    public init() {}

    public func areActivitiesEnabled() -> Bool {
        ActivityAuthorizationInfo().areActivitiesEnabled
    }

    public func currentActivities() -> [LiveActivitySnapshot] {
        Activity<MyCodeLiveActivityAttributes>.activities.map { activity in
            LiveActivitySnapshot(
                id: activity.id,
                attributes: activity.attributes,
                isAlive: activity.activityState == .active || activity.activityState == .stale
            )
        }
    }

    public func request(attributes: MyCodeLiveActivityAttributes, state: MyCodeLiveActivityAttributes.ContentState) throws -> String {
        // Use local Live Activity updates (`pushType: nil`) so Dynamic Island & Lock Screen
        // work without requiring APNs push entitlements or a hosted push gateway.
        let requested = try Activity.request(
            attributes: attributes,
            content: ActivityContent(state: state, staleDate: nil),
            pushType: nil
        )
        return requested.id
    }

    // Performing ActivityKit async mutations inside a nonisolated Sendable driver avoids
    // sending non-Sendable Activity<T> references across MainActor boundaries under Swift 6.
    public func update(id: String, state: MyCodeLiveActivityAttributes.ContentState) async {
        guard let activity = Activity<MyCodeLiveActivityAttributes>.activities.first(where: {
            $0.id == id && ($0.activityState == .active || $0.activityState == .stale)
        }) else {
            return
        }
        await activity.update(ActivityContent(state: state, staleDate: nil))
    }

    public func endAll() async {
        for activity in Activity<MyCodeLiveActivityAttributes>.activities {
            await activity.end(nil, dismissalPolicy: .immediate)
        }
    }
}

/// Coordinates iOS Live Activities (Dynamic Island & Lock Screen) with MyCodeStore's live counts.
/// Gracefully no-ops in unit tests or when the user disables Live Activities in Settings.
@MainActor
public final class MyCodeLiveActivityManager {
    private let driver: any MyCodeLiveActivityDriver
    private var currentActivityID: String?
    private var lastSyncedState: MyCodeLiveActivityAttributes.ContentState?
    private var pendingOperation: Task<Void, Never>?

    public init(driver: any MyCodeLiveActivityDriver = ActivityKitLiveActivityDriver()) {
        self.driver = driver
    }

    public func sync(
        enabled: Bool,
        host: HostProfile,
        runningCount: Int,
        pendingApprovalCount: Int,
        headline: String,
        activeRepo: String,
        activeBranch: String,
        activeProvider: String,
        activeThreadID: String? = nil
    ) {
        if !enabled || (runningCount == 0 && pendingApprovalCount == 0) {
            endAll()
            return
        }

        let attributes = MyCodeLiveActivityAttributes(
            hostName: host.name,
            tailscaleHost: host.tailscaleHost
        )
        let state = MyCodeLiveActivityAttributes.ContentState(
            runningCount: runningCount,
            pendingApprovalCount: pendingApprovalCount,
            headline: headline,
            activeRepo: activeRepo,
            activeBranch: activeBranch,
            activeProvider: activeProvider,
            latencyMs: host.latencyMs,
            progress: pendingApprovalCount > 0 ? 0.65 : 0.45,
            activeThreadID: activeThreadID
        )

        enqueue { [weak self] in
            await self?.reconcile(attributes: attributes, state: state)
        }
    }

    public func endAll() {
        enqueue { [weak self] in
            guard let self else { return }
            self.currentActivityID = nil
            self.lastSyncedState = nil
            await self.driver.endAll()
        }
    }

    internal func waitForPendingOperations() async {
        await pendingOperation?.value
    }

    // Serialize ActivityKit mutations so an in-flight endAll() never races with a
    // subsequent request() or update(), and stale IDs after Lock Screen dismissal
    // are always detected against live activities before deciding to update vs. request.
    private func enqueue(_ operation: @escaping @MainActor () async -> Void) {
        let previous = pendingOperation
        pendingOperation = Task { @MainActor in
            await previous?.value
            await operation()
        }
    }

    private func reconcile(
        attributes: MyCodeLiveActivityAttributes,
        state: MyCodeLiveActivityAttributes.ContentState
    ) async {
        guard driver.areActivitiesEnabled() else { return }

        let activities = driver.currentActivities()
        let matchingAlive = activities.first(where: {
            $0.isAlive && $0.id == currentActivityID && $0.attributes == attributes
        }) ?? activities.first(where: {
            $0.isAlive && $0.attributes == attributes
        })

        if let existing = matchingAlive {
            if currentActivityID == existing.id && lastSyncedState == state {
                return
            }
            currentActivityID = existing.id
            lastSyncedState = state
            await driver.update(id: existing.id, state: state)
            return
        }

        if activities.contains(where: \.isAlive) {
            await driver.endAll()
        }
        currentActivityID = nil
        lastSyncedState = nil

        do {
            let requestedID = try driver.request(attributes: attributes, state: state)
            currentActivityID = requestedID
            lastSyncedState = state
        } catch {
            // Activity.request fails in headless tests or when called from background;
            // leaving currentActivityID nil ensures the next foreground sync retries.
        }
    }
}
