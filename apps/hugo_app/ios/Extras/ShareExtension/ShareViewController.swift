import Foundation
import Social
import UniformTypeIdentifiers

/// iOS Share Extension forwarding shared URLs, text snippets, photos, and files
/// into the HUGO App Group container and opening `hugo://share` inside the main app.
final class ShareViewController: SLComposeServiceViewController {
    private static let appGroupID = "group.ai.hugo.app"
    private static let pendingShareKey = "hugo.pending_share_payload"

    override func isContentValid() -> Bool {
        true
    }

    override func didSelectPost() {
        guard let extensionItems = extensionContext?.inputItems as? [NSExtensionItem] else {
            extensionContext?.completeRequest(returningItems: nil, completionHandler: nil)
            return
        }

        var collectedText: String? = contentText?.trimmingCharacters(in: .whitespacesAndNewlines)
        var collectedURL: String?
        var attachments: [[String: Any]] = []
        let group = DispatchGroup()

        for item in extensionItems {
            for provider in item.attachments ?? [] {
                if provider.hasItemConformingToTypeIdentifier(UTType.url.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.url.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        if let url = raw as? URL {
                            collectedURL = url.absoluteString
                        }
                    }
                } else if provider.hasItemConformingToTypeIdentifier(UTType.image.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.image.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        if let fileURL = raw as? URL {
                            attachments.append([
                                "name": fileURL.lastPathComponent,
                                "uri": fileURL.absoluteString,
                                "mime_type": "image/jpeg"
                            ])
                        }
                    }
                } else if provider.hasItemConformingToTypeIdentifier(UTType.plainText.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.plainText.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        if let text = raw as? String, !text.isEmpty {
                            collectedText = text
                        }
                    }
                } else if provider.hasItemConformingToTypeIdentifier(UTType.data.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.data.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        if let fileURL = raw as? URL {
                            attachments.append([
                                "name": fileURL.lastPathComponent,
                                "uri": fileURL.absoluteString,
                                "mime_type": "application/octet-stream"
                            ])
                        }
                    }
                }
            }
        }

        group.notify(queue: .main) { [weak self] in
            guard let self = self else { return }
            let payload: [String: Any] = [
                "text": collectedText ?? "",
                "url": collectedURL ?? "",
                "attachments": attachments
            ]
            if let defaults = UserDefaults(suiteName: Self.appGroupID),
               let encoded = try? JSONSerialization.data(withJSONObject: payload) {
                defaults.set(encoded, forKey: Self.pendingShareKey)
            }
            self.extensionContext?.completeRequest(returningItems: nil, completionHandler: nil)
        }
    }

    override func configurationItems() -> [Any]! {
        []
    }
}
