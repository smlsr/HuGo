import 'package:material_ui/material_ui.dart';
import 'package:hugo_api/hugo_api.dart';

import '../../data/repos/repo_result.dart';

/// Parsed `hugo://` deep link target.
@immutable
class HugoDeepLinkTarget {
  const HugoDeepLinkTarget({
    required this.route,
    required this.kind,
    this.botId,
    this.conversationId,
    this.approvalId,
    this.fragment,
  });

  final String route;
  final HugoDeepLinkKind kind;
  final String? botId;
  final String? conversationId;
  final String? approvalId;
  final String? fragment;
}

enum HugoDeepLinkKind {
  bot,
  conversation,
  approvals,
  approvalDetail,
  settingsDevices,
  audit,
  notFound,
}

/// Parses a `hugo://` deep link URI strictly, rejecting unknown schemes,
/// traversal segments (`..`), and unrecognised hosts.
HugoDeepLinkTarget parseHugoDeepLink(String rawUri) {
  final trimmed = rawUri.trim();
  final uri = Uri.tryParse(trimmed);
  if (uri == null || uri.scheme.toLowerCase() != 'hugo') {
    return const HugoDeepLinkTarget(
      route: '/not-found',
      kind: HugoDeepLinkKind.notFound,
    );
  }

  final segments = <String>[
    if (uri.host.isNotEmpty) uri.host,
    ...uri.pathSegments.where((s) => s.isNotEmpty),
  ];
  if (segments.isEmpty || segments.any((s) => s == '.' || s == '..')) {
    return const HugoDeepLinkTarget(
      route: '/not-found',
      kind: HugoDeepLinkKind.notFound,
    );
  }

  final frag = uri.fragment.isNotEmpty ? uri.fragment : null;
  final suffix = frag != null ? '#$frag' : '';

  if (segments[0] == 'bots' && segments.length == 2) {
    final botId = segments[1];
    return HugoDeepLinkTarget(
      route: '/bots/$botId$suffix',
      kind: HugoDeepLinkKind.bot,
      botId: botId,
      fragment: frag,
    );
  }
  if (segments[0] == 'bots' &&
      segments.length == 4 &&
      segments[2] == 'c') {
    final botId = segments[1];
    final convId = segments[3];
    return HugoDeepLinkTarget(
      route: '/bots/$botId/c/$convId$suffix',
      kind: HugoDeepLinkKind.conversation,
      botId: botId,
      conversationId: convId,
      fragment: frag,
    );
  }
  if (segments[0] == 'approvals' && segments.length == 1) {
    return HugoDeepLinkTarget(
      route: '/approvals$suffix',
      kind: HugoDeepLinkKind.approvals,
      fragment: frag,
    );
  }
  if (segments[0] == 'approvals' && segments.length == 2) {
    final approvalId = segments[1];
    return HugoDeepLinkTarget(
      route: '/approvals/$approvalId$suffix',
      kind: HugoDeepLinkKind.approvalDetail,
      approvalId: approvalId,
      fragment: frag,
    );
  }
  if (segments[0] == 'settings' &&
      segments.length == 2 &&
      segments[1] == 'devices') {
    return const HugoDeepLinkTarget(
      route: '/settings/devices',
      kind: HugoDeepLinkKind.settingsDevices,
    );
  }
  if (segments[0] == 'audit' && segments.length == 1) {
    return const HugoDeepLinkTarget(
      route: '/audit',
      kind: HugoDeepLinkKind.audit,
    );
  }

  return const HugoDeepLinkTarget(
    route: '/not-found',
    kind: HugoDeepLinkKind.notFound,
  );
}

/// Resolution result when opening a `hugo://` deep link in the active account.
@immutable
class HugoDeepLinkResolution {
  const HugoDeepLinkResolution.found({
    required this.route,
    required this.target,
  }) : isNotFound = false;

  const HugoDeepLinkResolution.notFound({
    required this.target,
  })  : route = '/not-found',
        isNotFound = true;

  final String route;
  final HugoDeepLinkTarget target;
  final bool isNotFound;
}

/// Lookup function checking whether a bot exists and is visible in the active
/// account (404 / null on cross-tenant objects per `docs/spec/AUTH-TENANCY.md`).
typedef BotLookupFn = Future<Bot?> Function(String botId);

/// Resolves `hugo://` deep links and maps cross-account 404 bot lookups to a
/// non-leaking Not Found state without revealing tenant existence.
class HugoDeepLinkResolver {
  const HugoDeepLinkResolver({required this.lookupBot});

  final BotLookupFn lookupBot;

  Future<HugoDeepLinkResolution> resolve(String rawUri) async {
    final target = parseHugoDeepLink(rawUri);
    if (target.kind == HugoDeepLinkKind.notFound) {
      return HugoDeepLinkResolution.notFound(target: target);
    }

    if (target.botId != null && target.botId!.isNotEmpty) {
      try {
        final bot = await lookupBot(target.botId!);
        if (bot == null) {
          return HugoDeepLinkResolution.notFound(target: target);
        }
      } on HugoApiException catch (err) {
        if (err.statusCode == 404 || err.statusCode == 403) {
          return HugoDeepLinkResolution.notFound(target: target);
        }
        rethrow;
      }
    }

    return HugoDeepLinkResolution.found(route: target.route, target: target);
  }
}

/// Accessible Not Found view rendered when a `hugo://` deep link points to an
/// unknown or cross-account bot/resource (404).
class HugoDeepLinkNotFoundView extends StatelessWidget {
  const HugoDeepLinkNotFoundView({
    super.key,
    this.onReturnHome,
  });

  final VoidCallback? onReturnHome;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      key: const Key('deeplink-not-found-view'),
      body: Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: <Widget>[
              const Icon(Icons.link_off, size: 48),
              const SizedBox(height: 12),
              const Text(
                'Not found',
                key: Key('deeplink-not-found-title'),
                style: TextStyle(fontSize: 20, fontWeight: FontWeight.w600),
              ),
              const SizedBox(height: 8),
              const Text(
                'This link is unavailable or does not belong to your active workspace.',
                textAlign: TextAlign.center,
              ),
              if (onReturnHome != null) ...<Widget>[
                const SizedBox(height: 16),
                FilledButton(
                  key: const Key('deeplink-not-found-home-btn'),
                  onPressed: onReturnHome,
                  child: const Text('Back to Home'),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// Validated dropped file prepared for attachment into a HUGO chat composer.
@immutable
class HugoDroppedFile {
  const HugoDroppedFile({
    required this.name,
    required this.path,
    required this.sizeBytes,
    required this.mimeType,
  });

  final String name;
  final String path;
  final int sizeBytes;
  final String mimeType;
}

/// Result of validating one or more desktop drag-and-drop file payloads.
@immutable
class HugoFileDropResult {
  const HugoFileDropResult({
    required this.accepted,
    required this.rejectedReasons,
  });

  final List<HugoDroppedFile> accepted;
  final List<String> rejectedReasons;
}

/// Validates desktop drag-and-drop files before staging them into chat
/// attachments (size cap, safe filenames, and MIME type normalization).
class HugoFileDropController {
  const HugoFileDropController({
    this.maxFileBytes = defaultMaxFileBytes,
    this.maxFilesPerDrop = defaultMaxFilesPerDrop,
  });

  static const int defaultMaxFileBytes = 50 * 1024 * 1024; // 50 MiB
  static const int defaultMaxFilesPerDrop = 10;

  final int maxFileBytes;
  final int maxFilesPerDrop;

  HugoFileDropResult validateDrop(List<HugoDroppedFile> candidates) {
    final accepted = <HugoDroppedFile>[];
    final rejected = <String>[];

    for (final file in candidates) {
      if (accepted.length >= maxFilesPerDrop) {
        rejected.add('${file.name}: exceeds max $maxFilesPerDrop files per drop');
        continue;
      }
      final trimmedPath = file.path.trim();
      final trimmedName = file.name.trim();
      if (trimmedPath.isEmpty ||
          trimmedName.isEmpty ||
          trimmedPath.contains('\x00') ||
          trimmedName.contains('\x00')) {
        rejected.add('Invalid file path');
        continue;
      }
      if (file.sizeBytes < 0 || file.sizeBytes > maxFileBytes) {
        rejected.add('$trimmedName: exceeds ${(maxFileBytes / (1024 * 1024)).round()} MiB limit');
        continue;
      }
      accepted.add(
        HugoDroppedFile(
          name: trimmedName,
          path: trimmedPath,
          sizeBytes: file.sizeBytes,
          mimeType: file.mimeType.trim().isEmpty
              ? 'application/octet-stream'
              : file.mimeType.trim(),
        ),
      );
    }

    return HugoFileDropResult(
      accepted: List<HugoDroppedFile>.unmodifiable(accepted),
      rejectedReasons: List<String>.unmodifiable(rejected),
    );
  }
}
