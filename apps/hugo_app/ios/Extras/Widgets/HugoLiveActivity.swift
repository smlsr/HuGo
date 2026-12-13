import ActivityKit
import SwiftUI
import WidgetKit

/// ActivityKit attributes for an in-flight HUGO bot run displayed on the Lock
/// Screen and Dynamic Island (`CR-009`, `D-052`).
struct HugoRunActivityAttributes: ActivityAttributes {
    public struct ContentState: Codable, Hashable {
        var stepTitle: String
        var attentionState: String
        var statusLabel: String
        var progress: Double
        var pendingApprovals: Int
    }

    var runId: String
    var botName: String
    var deepLink: String
}

@available(iOS 16.2, *)
struct HugoRunLiveActivity: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: HugoRunActivityAttributes.self) { context in
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text(context.attributes.botName)
                        .font(.headline)
                    Spacer()
                    Text(context.state.statusLabel)
                        .font(.caption.bold())
                }
                Text(context.state.stepTitle)
                    .font(.subheadline)
                ProgressView(value: context.state.progress)
            }
            .padding()
            .widgetURL(URL(string: context.attributes.deepLink))
        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) {
                    Text(context.attributes.botName).font(.caption.bold())
                }
                DynamicIslandExpandedRegion(.trailing) {
                    Text(context.state.statusLabel).font(.caption)
                }
                DynamicIslandExpandedRegion(.bottom) {
                    Text(context.state.stepTitle).font(.footnote)
                }
            } compactLeading: {
                Text("HUGO").font(.caption2.bold())
            } compactTrailing: {
                Text(context.state.statusLabel).font(.caption2)
            } minimal: {
                Text(context.state.pendingApprovals > 0 ? "\(context.state.pendingApprovals)" : "H")
            }
            .widgetURL(URL(string: context.attributes.deepLink))
        }
    }
}
