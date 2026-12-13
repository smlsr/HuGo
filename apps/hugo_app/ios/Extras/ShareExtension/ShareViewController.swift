import Foundation
import Social
import UIKit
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

        let stateQueue = DispatchQueue(label: "ai.hugo.app.share.state")
        var collectedText: String? = contentText?.trimmingCharacters(in: .whitespacesAndNewlines)
        var collectedURL: String?
        var attachments: [[String: Any]] = []
        let group = DispatchGroup()

        for item in extensionItems {
            for provider in item.attachments ?? [] {
                // Check UTType.fileURL BEFORE UTType.url because fileURL conforms to url.
                if provider.hasItemConformingToTypeIdentifier(UTType.fileURL.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.fileURL.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        guard let sourceURL = raw as? URL,
                              let copied = Self.copyIntoAppGroupContainer(sourceURL: sourceURL) else {
                            return
                        }
                        stateQueue.sync {
                            attachments.append([
                                "name": copied.lastPathComponent,
                                "uri": copied.absoluteString,
                                "mime_type": Self.mimeTypeForURL(copied),
                            ])
                        }
                    }
                } else if provider.hasItemConformingToTypeIdentifier(UTType.image.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.image.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        let stagedURL: URL?
                        if let fileURL = raw as? URL {
                            stagedURL = Self.copyIntoAppGroupContainer(sourceURL: fileURL)
                        } else if let image = raw as? UIImage, let jpeg = image.jpegData(compressionQuality: 0.9) {
                            stagedURL = Self.writeDataIntoAppGroupContainer(data: jpeg, fileName: "shared-image.jpg")
                        } else if let data = raw as? Data {
                            stagedURL = Self.writeDataIntoAppGroupContainer(data: data, fileName: "shared-image.jpg")
                        } else {
                            stagedURL = nil
                        }
                        guard let dest = stagedURL else { return }
                        stateQueue.sync {
                            attachments.append([
                                "name": dest.lastPathComponent,
                                "uri": dest.absoluteString,
                                "mime_type": Self.mimeTypeForURL(dest, fallback: "image/jpeg"),
                            ])
                        }
                    }
                } else if provider.hasItemConformingToTypeIdentifier(UTType.url.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.url.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        if let url = raw as? URL, !url.isFileURL {
                            stateQueue.sync {
                                collectedURL = url.absoluteString
                            }
                        }
                    }
                } else if provider.hasItemConformingToTypeIdentifier(UTType.plainText.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.plainText.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        if let text = raw as? String, !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                            stateQueue.sync {
                                if collectedText?.isEmpty ?? true {
                                    collectedText = text
                                }
                            }
                        }
                    }
                } else if provider.hasItemConformingToTypeIdentifier(UTType.data.identifier) {
                    group.enter()
                    provider.loadItem(forTypeIdentifier: UTType.data.identifier, options: nil) { raw, _ in
                        defer { group.leave() }
                        let stagedURL: URL?
                        if let fileURL = raw as? URL {
                            stagedURL = Self.copyIntoAppGroupContainer(sourceURL: fileURL)
                        } else if let data = raw as? Data {
                            stagedURL = Self.writeDataIntoAppGroupContainer(data: data, fileName: "shared-file.bin")
                        } else {
                            stagedURL = nil
                        }
                        guard let dest = stagedURL else { return }
                        stateQueue.sync {
                            attachments.append([
                                "name": dest.lastPathComponent,
                                "uri": dest.absoluteString,
                                "mime_type": Self.mimeTypeForURL(dest),
                            ])
                        }
                    }
                }
            }
        }

        group.notify(queue: .main) { [weak self] in
            guard let self = self else { return }
            let payload: [String: Any] = stateQueue.sync {
                [
                    "text": collectedText ?? "",
                    "url": collectedURL ?? "",
                    "attachments": attachments,
                ]
            }
            if let defaults = UserDefaults(suiteName: Self.appGroupID),
               let encoded = try? JSONSerialization.data(withJSONObject: payload) {
                defaults.set(encoded, forKey: Self.pendingShareKey)
            }
            self.openHostAppShareRoute {
                self.extensionContext?.completeRequest(returningItems: nil, completionHandler: nil)
            }
        }
    }

    override func configurationItems() -> [Any]! {
        []
    }

    private func openHostAppShareRoute(completion: @escaping () -> Void) {
        guard let url = URL(string: "hugo://share") else {
            completion()
            return
        }
        DispatchQueue.main.async { [weak self] in
            var responder: UIResponder? = self
            while let current = responder, !(current is UIApplication) {
                responder = current.next
            }
            let selector = NSSelectorFromString("openURL:options:completionHandler:")
            guard let app = responder as? UIApplication,
                  app.responds(to: selector),
                  let imp = app.method(for: selector) else {
                completion()
                return
            }
            typealias OpenURL = @convention(c) (
                AnyObject,
                Selector,
                NSURL,
                NSDictionary,
                (@convention(block) (Bool) -> Void)?
            ) -> Void
            unsafeBitCast(imp, to: OpenURL.self)(app, selector, url as NSURL, NSDictionary()) { _ in
                DispatchQueue.main.async { completion() }
            }
        }
    }

    private static func sharedInboxDirectory() -> URL? {
        guard let container = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroupID) else {
            return nil
        }
        let inbox = container.appendingPathComponent("SharedInbox", isDirectory: true)
        try? FileManager.default.createDirectory(at: inbox, withIntermediateDirectories: true)
        return inbox
    }

    private static func copyIntoAppGroupContainer(sourceURL: URL) -> URL? {
        guard let inbox = sharedInboxDirectory() else { return nil }
        let safeName = sourceURL.lastPathComponent.isEmpty ? "shared-file" : sourceURL.lastPathComponent
        let dest = inbox.appendingPathComponent("\(UUID().uuidString)-\(safeName)")
        let scoped = sourceURL.startAccessingSecurityScopedResource()
        defer {
            if scoped { sourceURL.stopAccessingSecurityScopedResource() }
        }
        do {
            try FileManager.default.copyItem(at: sourceURL, to: dest)
            return dest
        } catch {
            return nil
        }
    }

    private static func writeDataIntoAppGroupContainer(data: Data, fileName: String) -> URL? {
        guard let inbox = sharedInboxDirectory() else { return nil }
        let dest = inbox.appendingPathComponent("\(UUID().uuidString)-\(fileName)")
        do {
            try data.write(to: dest, options: .atomic)
            return dest
        } catch {
            return nil
        }
    }

    private static func mimeTypeForURL(_ url: URL, fallback: String = "application/octet-stream") -> String {
        if let utType = UTType(filenameExtension: url.pathExtension),
           let mime = utType.preferredMIMEType {
            return mime
        }
        return fallback
    }
}
