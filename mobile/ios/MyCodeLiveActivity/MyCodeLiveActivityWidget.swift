import ActivityKit
import SwiftUI
import WidgetKit

/// Dynamic Island & Lock Screen Live Activity showing Agent activity and pending approvals.
struct MyCodeLiveActivityWidget: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: MyCodeLiveActivityAttributes.self) { context in
            let hasPending = context.state.pendingApprovalCount > 0
            let statusColor = hasPending
                ? Color(red: 0.96, green: 0.74, blue: 0.28)
                : Color(red: 0.32, green: 0.84, blue: 0.60)

            // Lock Screen / Banner presentation
            VStack(alignment: .leading, spacing: 8) {
                HStack(spacing: 10) {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(Color(red: 0.08, green: 0.09, blue: 0.13))
                        .overlay(
                            Image(systemName: "arrow.triangle.branch")
                                .font(.system(size: 12, weight: .bold))
                                .foregroundStyle(.white)
                        )
                        .frame(width: 26, height: 26)

                    Text("MyCode · \(context.attributes.hostName)")
                        .font(.subheadline.weight(.semibold))
                        .foregroundStyle(.white)
                        .lineLimit(1)

                    Spacer(minLength: 0)

                    Text(hasPending ? "\(context.state.pendingApprovalCount) 待审批" : "\(context.state.runningCount) 运行中")
                        .font(.caption.weight(.semibold))
                        .monospacedDigit()
                        .foregroundStyle(statusColor)
                        .fixedSize(horizontal: true, vertical: false)
                }

                Text(context.state.headline)
                    .font(.subheadline)
                    .foregroundStyle(.white.opacity(0.86))
                    .lineLimit(hasPending ? 3 : 2)

                // The workspace summary can refer to a different thread than the approval.
                if !hasPending {
                    Label {
                        Text("\(context.state.activeRepo) · \(context.state.activeBranch)")
                            .lineLimit(1)
                            .truncationMode(.middle)
                    } icon: {
                        Image(systemName: "arrow.triangle.branch")
                    }
                    .font(.caption.monospaced())
                    .foregroundStyle(.white.opacity(0.72))
                }
            }
            .padding(16)
            .activityBackgroundTint(Color(red: 0.09, green: 0.10, blue: 0.13))
            .activitySystemActionForegroundColor(.white)
            .widgetURL(context.state.deepLinkURL)
        } dynamicIsland: { context in
            let hasPending = context.state.pendingApprovalCount > 0
            let statusColor = hasPending
                ? Color(red: 0.96, green: 0.74, blue: 0.28)
                : Color(red: 0.32, green: 0.84, blue: 0.60)

            return DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    HStack(spacing: 6) {
                        Circle()
                            .fill(statusColor)
                            .frame(width: 8, height: 8)
                        Text(context.attributes.hostName)
                            .font(.system(size: 12.5, weight: .semibold))
                            .lineLimit(1)
                    }
                }
                DynamicIslandExpandedRegion(.trailing) {
                    Text("\(context.state.latencyMs)ms")
                        .font(.system(size: 11, weight: .semibold, design: .monospaced))
                        .foregroundStyle(Color(red: 0.32, green: 0.84, blue: 0.60))
                }
                DynamicIslandExpandedRegion(.center) {
                    Text(context.state.headline)
                        .font(.system(size: 12))
                        .foregroundStyle(.white.opacity(0.86))
                        .lineLimit(2)
                }
                DynamicIslandExpandedRegion(.bottom) {
                    HStack {
                        Text("\(context.state.activeRepo) · \(context.state.activeBranch)")
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(.white.opacity(0.65))
                            .lineLimit(1)
                        Spacer()
                        Text(hasPending ? "\(context.state.pendingApprovalCount) 待审批" : "\(context.state.runningCount) 运行中")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(statusColor)
                    }
                }
            } compactLeading: {
                HStack(spacing: 4) {
                    Circle()
                        .fill(statusColor)
                        .frame(width: 7, height: 7)
                    Text(hasPending ? "\(context.state.pendingApprovalCount) 审批" : "\(context.state.runningCount) 运行")
                        .font(.system(size: 11, weight: .semibold))
                }
            } compactTrailing: {
                Text("\(context.state.latencyMs)ms")
                    .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                    .foregroundStyle(.white.opacity(0.72))
            } minimal: {
                Circle()
                    .fill(statusColor)
                    .frame(width: 8, height: 8)
            }
            .widgetURL(context.state.deepLinkURL)
        }
    }
}
