// Target membership: Runner (main app) only — AppShortcutsProvider and openAppWhenRun intents cannot run in an extension.
import AppIntents
import Foundation

/// Siri / iOS Shortcuts App Intent for asking a HUGO bot directly.
@available(iOS 16.0, *)
struct AskHugoBotIntent: AppIntent {
    static let title: LocalizedStringResource = "Ask HUGO Bot"
    static let description = IntentDescription("Send a prompt to a HUGO bot.")
    static let openAppWhenRun: Bool = true

    @Parameter(title: "Bot")
    var botSlug: String?

    @Parameter(title: "Prompt")
    var prompt: String

    func perform() async throws -> some IntentResult {
        let slug = (botSlug?.isEmpty == false) ? botSlug! : "atlas"
        if let defaults = UserDefaults(suiteName: "group.ai.hugo.app") {
            defaults.set(["action": "ask_bot", "bot_id": slug, "prompt": prompt], forKey: "hugo.pending_shortcut")
        }
        return .result()
    }
}

@available(iOS 16.0, *)
struct OpenHugoApprovalsIntent: AppIntent {
    static let title: LocalizedStringResource = "Open HUGO Approvals"
    static let description = IntentDescription("Jump straight to pending HUGO approvals.")
    static let openAppWhenRun: Bool = true

    func perform() async throws -> some IntentResult {
        if let defaults = UserDefaults(suiteName: "group.ai.hugo.app") {
            defaults.set(["action": "open_approvals"], forKey: "hugo.pending_shortcut")
        }
        return .result()
    }
}

@available(iOS 16.0, *)
struct HugoAppShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(
            intent: AskHugoBotIntent(),
            phrases: ["Ask \(.applicationName)", "Message a bot in \(.applicationName)"],
            shortTitle: "Ask HUGO Bot",
            systemImageName: "bubble.left.and.bubble.right"
        )
        AppShortcut(
            intent: OpenHugoApprovalsIntent(),
            phrases: ["Open \(.applicationName) approvals", "Check \(.applicationName) approvals"],
            shortTitle: "Open Approvals",
            systemImageName: "checkmark.shield"
        )
    }
}
