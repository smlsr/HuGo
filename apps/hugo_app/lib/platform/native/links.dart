import 'package:material_ui/material_ui.dart';
import 'package:hugo_api/hugo_api.dart';

import '../../app/router.dart';
import '../../data/repos/repo_result.dart';

final RegExp _safeSegmentPattern = RegExp(r'^[A-Za-z0-9_-]{1,128}$');
final RegExp _encodedTraversalOrSlash =
    RegExp(r'%2f|%5c|%2e|%00', caseSensitive: false);
final RegExp _controlCharsPattern = RegExp(r'[\x00-\x1f\x7f]');

/// Returns true iff [segment] is a safe identifier/slug segment with no slashes,
/// backslashes, traversal dots, percent encodings, query, or fragment chars.
bool isSafeRouteSegment(String segment) => _safeSegmentPattern.hasMatch(segment);

/// Parsed `hugo://` deep link target mapped strictly to routes registered in
/// `HugoRoutes` (`apps/hugo_app/lib/app/router.dart`).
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
  roster,
  bot,
  conversation,
  approvals,
  approvalDetail,
  settingsDevices,
  settingsProfile,
  settings,
  routines,
  skills,
  plugins,
  mcp,
  companions,
  models,
  audit,
  health,
  link,
  channel,
  computer,
  share,
  voice,
  notFound,
}

const Map<String, (String, HugoDeepLinkKind)> _singleSegmentRoutes =
    <String, (String, HugoDeepLinkKind)>{
  'roster': (HugoRoutes.roster, HugoDeepLinkKind.roster),
  'routines': (HugoRoutes.routines, HugoDeepLinkKind.routines),
  'skills': (HugoRoutes.skills, HugoDeepLinkKind.skills),
  'plugins': (HugoRoutes.plugins, HugoDeepLinkKind.plugins),
  'mcp': (HugoRoutes.mcp, HugoDeepLinkKind.mcp),
  'companions': (HugoRoutes.companions, HugoDeepLinkKind.companions),
  'devices': (HugoRoutes.devices, HugoDeepLinkKind.settingsDevices),
  'models': (HugoRoutes.models, HugoDeepLinkKind.models),
  'audit': (HugoRoutes.audit, HugoDeepLinkKind.audit),
  'health': (HugoRoutes.health, HugoDeepLinkKind.health),
  'settings': (HugoRoutes.settings, HugoDeepLinkKind.settings),
  'link': (HugoRoutes.link, HugoDeepLinkKind.link),
  'share': (HugoRoutes.roster, HugoDeepLinkKind.share),
  'voice': (HugoRoutes.roster, HugoDeepLinkKind.voice),
};

bool _hasRawPathInjection(String raw) {
  if (raw.isEmpty ||
      _controlCharsPattern.hasMatch(raw) ||
      raw.contains(r'\') ||
      _encodedTraversalOrSlash.hasMatch(raw)) {
    return true;
  }
  return false;
}

HugoDeepLinkTarget _mapAllowedSegments(
  List<String> segments, {
  String? fragment,
  Map<String, String> queryParameters = const <String, String>{},
}) {
  if (segments.isEmpty) {
    return const HugoDeepLinkTarget(
      route: HugoRoutes.roster,
      kind: HugoDeepLinkKind.roster,
    );
  }
  for (final seg in segments) {
    if (!isSafeRouteSegment(seg)) {
      return const HugoDeepLinkTarget(
        route: '/not-found',
        kind: HugoDeepLinkKind.notFound,
      );
    }
  }
  String? validFrag;
  if (fragment != null && fragment.isNotEmpty) {
    if (!isSafeRouteSegment(fragment)) {
      return const HugoDeepLinkTarget(
        route: '/not-found',
        kind: HugoDeepLinkKind.notFound,
      );
    }
    validFrag = fragment;
  }
  final suffix = validFrag != null ? '#$validFrag' : '';

  if (segments.length == 1) {
    if (segments[0] == 'approvals') {
      final qId = queryParameters['approval_id'];
      if (qId != null && qId.isNotEmpty) {
        if (!isSafeRouteSegment(qId)) {
          return const HugoDeepLinkTarget(
            route: '/not-found',
            kind: HugoDeepLinkKind.notFound,
          );
        }
        return HugoDeepLinkTarget(
          route:
              '${HugoRoutes.approvals}?approval_id=${Uri.encodeQueryComponent(qId)}$suffix',
          kind: HugoDeepLinkKind.approvalDetail,
          approvalId: qId,
          fragment: validFrag,
        );
      }
      return HugoDeepLinkTarget(
        route: '${HugoRoutes.approvals}$suffix',
        kind: HugoDeepLinkKind.approvals,
        fragment: validFrag,
      );
    }
    final single = _singleSegmentRoutes[segments[0]];
    if (single != null) {
      return HugoDeepLinkTarget(
        route: '${single.$1}$suffix',
        kind: single.$2,
        fragment: validFrag,
      );
    }
    return const HugoDeepLinkTarget(
      route: '/not-found',
      kind: HugoDeepLinkKind.notFound,
    );
  }

  if (segments.length == 2) {
    switch (segments[0]) {
      case 'voice':
        final botSlug = segments[1];
        if (botSlug.toLowerCase() == 'new') {
          return const HugoDeepLinkTarget(
            route: '/not-found',
            kind: HugoDeepLinkKind.notFound,
          );
        }
        return HugoDeepLinkTarget(
          route: '${HugoRoutes.botPanelPath(botSlug)}$suffix',
          kind: HugoDeepLinkKind.voice,
          botId: botSlug,
          fragment: validFrag,
        );
      case 'bots':
        final botId = segments[1];
        // Reject `new` so bot deep links cannot collide with the `/bots/new` wizard.
        if (botId.toLowerCase() == 'new') {
          return const HugoDeepLinkTarget(
            route: '/not-found',
            kind: HugoDeepLinkKind.notFound,
          );
        }
        return HugoDeepLinkTarget(
          route: '${HugoRoutes.botPanelPath(botId)}$suffix',
          kind: HugoDeepLinkKind.bot,
          botId: botId,
          fragment: validFrag,
        );
      case 'approvals':
        final approvalId = segments[1];
        return HugoDeepLinkTarget(
          route:
              '${HugoRoutes.approvals}?approval_id=${Uri.encodeQueryComponent(approvalId)}$suffix',
          kind: HugoDeepLinkKind.approvalDetail,
          approvalId: approvalId,
          fragment: validFrag,
        );
      case 'settings':
        if (segments[1] == 'devices') {
          return HugoDeepLinkTarget(
            route: '${HugoRoutes.devices}$suffix',
            kind: HugoDeepLinkKind.settingsDevices,
            fragment: validFrag,
          );
        }
        if (segments[1] == 'profile') {
          return HugoDeepLinkTarget(
            route: '${HugoRoutes.settingsProfile}$suffix',
            kind: HugoDeepLinkKind.settingsProfile,
            fragment: validFrag,
          );
        }
      case 'channels':
        return HugoDeepLinkTarget(
          route: '${HugoRoutes.channelPath(segments[1])}$suffix',
          kind: HugoDeepLinkKind.channel,
          fragment: validFrag,
        );
    }
  }

  if (segments.length == 3) {
    if (segments[0] == 'bots') {
      final botId = segments[1];
      if (botId.toLowerCase() == 'new') {
        return const HugoDeepLinkTarget(
          route: '/not-found',
          kind: HugoDeepLinkKind.notFound,
        );
      }
      switch (segments[2]) {
        case 'panel':
          return HugoDeepLinkTarget(
            route: '${HugoRoutes.botPanelPath(botId)}$suffix',
            kind: HugoDeepLinkKind.bot,
            botId: botId,
            fragment: validFrag,
          );
        case 'teach':
          return HugoDeepLinkTarget(
            route: '${HugoRoutes.teachPath(botId)}$suffix',
            kind: HugoDeepLinkKind.bot,
            botId: botId,
            fragment: validFrag,
          );
        case 'memory':
          return HugoDeepLinkTarget(
            route: '${HugoRoutes.botMemoryPath(botId)}$suffix',
            kind: HugoDeepLinkKind.bot,
            botId: botId,
            fragment: validFrag,
          );
      }
    }
    if (segments[0] == 'computers') {
      final computerId = segments[1];
      switch (segments[2]) {
        case 'live':
          return HugoDeepLinkTarget(
            route: '${HugoRoutes.liveComputerPath(computerId)}$suffix',
            kind: HugoDeepLinkKind.computer,
            fragment: validFrag,
          );
        case 'tools':
          return HugoDeepLinkTarget(
            route: '${HugoRoutes.computerToolsPath(computerId)}$suffix',
            kind: HugoDeepLinkKind.computer,
            fragment: validFrag,
          );
      }
    }
  }

  if (segments.length == 4 && segments[0] == 'bots' && segments[2] == 'c') {
    final botId = segments[1];
    final convId = segments[3];
    if (botId.toLowerCase() == 'new') {
      return const HugoDeepLinkTarget(
        route: '/not-found',
        kind: HugoDeepLinkKind.notFound,
      );
    }
    return HugoDeepLinkTarget(
      route: HugoRoutes.chatPath(botId, convId, fragment: validFrag),
      kind: HugoDeepLinkKind.conversation,
      botId: botId,
      conversationId: convId,
      fragment: validFrag,
    );
  }

  return const HugoDeepLinkTarget(
    route: '/not-found',
    kind: HugoDeepLinkKind.notFound,
  );
}

/// Parses a `hugo://` deep link URI strictly, rejecting unknown schemes,
/// raw percent-encoded path separators/traversal (`%2f`, `%5c`, `%2e`),
/// unallowlisted route segments, and unrecognised hosts.
HugoDeepLinkTarget parseHugoDeepLink(String rawUri) {
  final trimmed = rawUri.trim();
  if (_hasRawPathInjection(trimmed)) {
    return const HugoDeepLinkTarget(
      route: '/not-found',
      kind: HugoDeepLinkKind.notFound,
    );
  }
  final uri = Uri.tryParse(trimmed);
  if (uri == null ||
      uri.scheme.toLowerCase() != 'hugo' ||
      uri.userInfo.isNotEmpty) {
    return const HugoDeepLinkTarget(
      route: '/not-found',
      kind: HugoDeepLinkKind.notFound,
    );
  }

  if (_hasRawPathInjection(uri.path.isEmpty ? 'ok' : uri.path)) {
    return const HugoDeepLinkTarget(
      route: '/not-found',
      kind: HugoDeepLinkKind.notFound,
    );
  }

  final segments = <String>[
    if (uri.host.isNotEmpty) uri.host,
    ...uri.pathSegments.where((s) => s.isNotEmpty),
  ];
  if (segments.isEmpty) {
    return const HugoDeepLinkTarget(
      route: '/not-found',
      kind: HugoDeepLinkKind.notFound,
    );
  }

  return _mapAllowedSegments(
    segments,
    fragment: uri.fragment.isNotEmpty ? uri.fragment : null,
    queryParameters: uri.queryParameters,
  );
}

/// Validates an internal app route (either a `hugo://` URI or an allowlisted
/// app-relative `/...` route), checking decoded segments strictly against
/// registered `HugoRoutes` paths. Returns `null` if invalid or outside allowlist.
String? sanitizeInternalAppRoute(String? raw) {
  if (raw == null) return null;
  final trimmed = raw.trim();
  if (_hasRawPathInjection(trimmed)) {
    return null;
  }

  if (trimmed.startsWith('/')) {
    if (trimmed.startsWith('//')) return null;
    final uri = Uri.tryParse(trimmed);
    if (uri == null || uri.hasScheme || uri.hasAuthority) return null;
    if (uri.path == '/') {
      if (uri.fragment.isNotEmpty && !isSafeRouteSegment(uri.fragment)) {
        return null;
      }
      return uri.fragment.isNotEmpty
          ? '${HugoRoutes.roster}#${uri.fragment}'
          : HugoRoutes.roster;
    }
    final segments = uri.pathSegments.where((s) => s.isNotEmpty).toList();
    final target = _mapAllowedSegments(
      segments,
      fragment: uri.fragment.isNotEmpty ? uri.fragment : null,
      queryParameters: uri.queryParameters,
    );
    return target.kind == HugoDeepLinkKind.notFound ? null : target.route;
  }

  final target = parseHugoDeepLink(trimmed);
  return target.kind == HugoDeepLinkKind.notFound ? null : target.route;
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
        rejected.add(
          '$trimmedName: exceeds ${(maxFileBytes / (1024 * 1024)).round()} MiB limit',
        );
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
