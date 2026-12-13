import AppIntents
import Foundation

/// Siri / iOS Shortcuts App Intent for asking a HUGO bot directly.
@available(iOS 16.0, *)
struct AskHugoBotIntent: AppIntent {
    static var title: LocalizedStringResource = "Ask HUGO Bot"
    static var description = IntentDescription("Send a prompt to a HUGO bot.")
    static var openAppWhenRun: Bool = true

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
    static var title: LocalizedStringResource = "Open HUGO Approvals"
    static var description = IntentDescription("Jump straight to pending HUGO approvals.")
    static var openAppWhenRun: Bool = true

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
            phrases: ["Ask \(\.$botSlug) in \(.applicationName)", "Ask \(.applicationName)"],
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
