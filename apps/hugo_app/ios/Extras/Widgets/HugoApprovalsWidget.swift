import SwiftUI
import WidgetKit

struct HugoApprovalsEntry: TimelineEntry {
    let date: Date
    let attentionState: String
    let statusLabel: String
    let pendingApprovals: Int
    let activeRuns: Int
    let primaryRoute: String

    static func defaultEntry(date: Date = Date()) -> HugoApprovalsEntry {
        HugoApprovalsEntry(
            date: date,
            attentionState: "idle",
            statusLabel: "Ready",
            pendingApprovals: 0,
            activeRuns: 0,
            primaryRoute: "/approvals"
        )
    }
}

struct HugoApprovalsProvider: TimelineProvider {
    private static let appGroupID = "group.ai.hugo.app"
    private static let widgetDataKey = "hugo.widget.summary"

    func placeholder(in context: Context) -> HugoApprovalsEntry {
        HugoApprovalsEntry.defaultEntry()
    }

    func getSnapshot(in context: Context, completion: @escaping (HugoApprovalsEntry) -> Void) {
        completion(loadEntry())
    }

    func getTimeline(in context: Context, completion: @escaping (Timeline<HugoApprovalsEntry>) -> Void) {
        let entry = loadEntry()
        let nextRefresh = Calendar.current.date(byAdding: .minute, value: 15, to: Date()) ?? Date()
        completion(Timeline(entries: [entry], policy: .after(nextRefresh)))
    }

    private func loadEntry() -> HugoApprovalsEntry {
        guard let defaults = UserDefaults(suiteName: Self.appGroupID),
              let data = defaults.data(forKey: Self.widgetDataKey),
              let json = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return HugoApprovalsEntry.defaultEntry()
        }
        return HugoApprovalsEntry(
            date: Date(),
            attentionState: json["attention_state"] as? String ?? "idle",
            statusLabel: json["status_label"] as? String ?? "Ready",
            pendingApprovals: json["pending_approvals"] as? Int ?? 0,
            activeRuns: json["active_runs"] as? Int ?? 0,
            primaryRoute: json["primary_route"] as? String ?? "/approvals"
        )
    }
}

private extension View {
    @ViewBuilder
    func hugoWidgetBackground() -> some View {
        if #available(iOSApplicationExtension 17.0, *) {
            containerBackground(for: .widget) {
                Color(uiColor: .systemBackground)
            }
        } else {
            padding().background(Color(uiColor: .systemBackground))
        }
    }
}

struct HugoApprovalsWidgetView: View {
    var entry: HugoApprovalsEntry

    private var deepLinkURL: URL? {
        let normalized = entry.primaryRoute.hasPrefix("/")
            ? entry.primaryRoute
            : "/\(entry.primaryRoute)"
        return URL(string: "hugo:/\(normalized)")
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text("HUGO")
                .font(.caption.bold())
            Text(entry.statusLabel)
                .font(.headline)
            Text("Approvals: \(entry.pendingApprovals) • Active: \(entry.activeRuns)")
                .font(.caption2)
        }
        .hugoWidgetBackground()
        .widgetURL(deepLinkURL)
    }
}

struct HugoApprovalsWidget: Widget {
    let kind: String = "HugoApprovalsWidget"

    var body: some WidgetConfiguration {
        StaticConfiguration(kind: kind, provider: HugoApprovalsProvider()) { entry in
            HugoApprovalsWidgetView(entry: entry)
        }
        .configurationDisplayName("HUGO Status & Approvals")
        .description("Shows pending approvals, active runs, and attention status.")
        .supportedFamilies([.systemSmall, .systemMedium])
    }
}

@main
struct HugoWidgetsBundle: WidgetBundle {
    @WidgetBundleBuilder
    var body: some Widget {
        HugoApprovalsWidget()
        if #available(iOS 16.2, *) {
            HugoRunLiveActivity()
        }
    }
}
