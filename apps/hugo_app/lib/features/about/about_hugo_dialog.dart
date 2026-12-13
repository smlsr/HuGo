import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/version_footer.dart';
import '../../platform/build_info.dart';
import '../../platform/sidecar/supervisor.dart';

/// Fleet parity classification rendered in [AboutHugoDialog].
enum FleetParityStatus {
  match('MATCH', HugoStatusKind.ok),
  drift('DRIFT', HugoStatusKind.warn),
  unreachable('UNREACHABLE', HugoStatusKind.error);

  const FleetParityStatus(this.label, this.pillKind);

  final String label;
  final HugoStatusKind pillKind;
}

/// Live local `hugod` daemon version derived from [sidecarStateProvider]
/// whenever the desktop sidecar is running or attached (still overridable in tests).
final connectedHugodVersionProvider = Provider<String?>((ref) {
  final sidecarState = ref.watch(sidecarStateProvider).asData?.value;
  if (sidecarState == null) return null;
  if (sidecarState.status != SidecarStatus.running &&
      sidecarState.status != SidecarStatus.attached) {
    return null;
  }
  final version = sidecarState.daemonVersion?.trim();
  if (version == null || version.isEmpty) return null;
  return version;
});

/// Resolves the canonical platform slug (`macos`, `windows`, `linux`, `ios`,
/// `android`, `web`) without relying on `dart:io` so it works on every target.
String resolveClientPlatformLabel([TargetPlatform? overridePlatform]) {
  if (kIsWeb && overridePlatform == null) {
    return 'web';
  }
  final platform = overridePlatform ?? defaultTargetPlatform;
  switch (platform) {
    case TargetPlatform.macOS:
      return 'macos';
    case TargetPlatform.windows:
      return 'windows';
    case TargetPlatform.linux:
      return 'linux';
    case TargetPlatform.iOS:
      return 'ios';
    case TargetPlatform.android:
      return 'android';
    case TargetPlatform.fuchsia:
      return 'fuchsia';
  }
}

/// Computes fleet version parity between [localInfo] and [fleetVersion].
FleetParityStatus resolveFleetParity(
  UiBuildInfo localInfo, {
  String? fleetVersion,
  bool isUnreachable = false,
}) {
  if (isUnreachable) {
    return FleetParityStatus.unreachable;
  }
  final remote = fleetVersion?.trim() ?? '';
  if (remote.isEmpty || remote == 'unreachable') {
    return FleetParityStatus.unreachable;
  }
  if (remote == localInfo.version) {
    return FleetParityStatus.match;
  }
  final parts = remote.split('.');
  if (parts.length == 5) {
    final remoteHash = parts[4];
    if (remoteHash.isNotEmpty &&
        remoteHash != 'dev' &&
        remoteHash != '—' &&
        remoteHash == localInfo.shortHash) {
      return FleetParityStatus.match;
    }
  }
  return FleetParityStatus.drift;
}

/// Formats a deterministic, secret-free diagnostics string for clipboard copy.
String formatFlutterDiagnostics({
  required UiBuildInfo buildInfo,
  required String platformLabel,
  String? hugodVersion,
  String? fleetVersion,
  required FleetParityStatus parity,
}) {
  final apiLabel = (fleetVersion == null || fleetVersion.trim().isEmpty)
      ? 'unreachable'
      : fleetVersion.trim();
  final daemonLabel = (hugodVersion == null || hugodVersion.trim().isEmpty)
      ? 'not-connected'
      : hugodVersion.trim();
  return 'HuGo ${platformLabel.toUpperCase()} v${buildInfo.version} '
      '| Build: #${buildInfo.build} '
      '| Commit: ${buildInfo.shortHash} '
      '| Built: ${buildInfo.buildDate} '
      '| Platform: $platformLabel '
      '| hugod: $daemonLabel '
      '| API: $apiLabel '
      '| Parity: ${parity.label}';
}

/// Native `About HuGo` dialog showing compile-time stamped [UiBuildInfo],
/// OS platform, connected `hugod` version, and live reactive fleet parity
/// (`MATCH`/`DRIFT`/`UNREACHABLE`) watched from [fleetVersionStateProvider].
class AboutHugoDialog extends ConsumerStatefulWidget {
  const AboutHugoDialog({
    super.key,
    this.buildInfo,
    this.fleetVersion,
    this.isUnreachable,
    this.hugodVersion,
    this.platformLabel,
    this.onOpenHealth,
    this.onCopy,
  });

  final UiBuildInfo? buildInfo;
  final String? fleetVersion;
  final bool? isUnreachable;
  final String? hugodVersion;
  final String? platformLabel;
  final VoidCallback? onOpenHealth;
  final Future<void> Function(String text)? onCopy;

  @override
  ConsumerState<AboutHugoDialog> createState() => _AboutHugoDialogState();
}

class _AboutHugoDialogState extends ConsumerState<AboutHugoDialog> {
  bool _copied = false;

  Future<void> _handleCopy(String diagnostics) async {
    final onCopy = widget.onCopy;
    if (onCopy != null) {
      await onCopy(diagnostics);
    } else {
      await Clipboard.setData(ClipboardData(text: diagnostics));
    }
    if (mounted) {
      setState(() {
        _copied = true;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final UiBuildInfo info = widget.buildInfo ?? ref.watch(buildInfoProvider);
    final FleetVersionState liveFleet = ref.watch(fleetVersionStateProvider);
    final String? effectiveFleetVersion =
        widget.fleetVersion ?? liveFleet.fleetVersion;
    final bool effectiveIsUnreachable = widget.isUnreachable ??
        (widget.fleetVersion != null ? false : liveFleet.isUnreachable);

    final hugodVersion =
        widget.hugodVersion ?? ref.watch(connectedHugodVersionProvider);
    final platform = widget.platformLabel ?? resolveClientPlatformLabel();
    final parity = resolveFleetParity(
      info,
      fleetVersion: effectiveFleetVersion,
      isUnreachable: effectiveIsUnreachable,
    );
    final apiVersionDisplay =
        (effectiveIsUnreachable ||
                effectiveFleetVersion == null ||
                effectiveFleetVersion.trim().isEmpty)
            ? 'unreachable'
            : effectiveFleetVersion.trim();
    final diagnostics = formatFlutterDiagnostics(
      buildInfo: info,
      platformLabel: platform,
      hugodVersion: hugodVersion,
      fleetVersion: apiVersionDisplay,
      parity: parity,
    );

    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final monoFamily = tokens.typeFontMono.split(',').first.trim();

    return Dialog(
      key: const Key('about-dialog'),
      backgroundColor: tokens.surfaceElevated,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(tokens.radiusLg),
        side: BorderSide(
          color: tokens.fillBorderStrong,
          width: hugo.isHighContrast ? 1.5 : 1.0,
        ),
      ),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 440),
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: <Widget>[
              Text(
                'About HuGo',
                style: TextStyle(
                  fontSize: tokens.typeHeadingSize,
                  fontWeight: hugoFontWeight(tokens.typeHeadingWeight),
                  color: tokens.inkPrimary,
                ),
              ),
              const SizedBox(height: 4),
              Text(
                'Build-time version metadata and fleet parity.',
                style: TextStyle(
                  fontSize: tokens.typeCaptionSize,
                  color: tokens.inkSecondary,
                ),
              ),
              const SizedBox(height: 16),
              _MetadataRow(
                label: 'Version',
                value: info.version,
                monoFamily: monoFamily,
                valueKey: const Key('about-dialog-version'),
              ),
              _MetadataRow(
                label: 'Build',
                value: '#${info.build}',
                monoFamily: monoFamily,
              ),
              _MetadataRow(
                label: 'Commit',
                value: info.shortHash,
                monoFamily: monoFamily,
              ),
              _MetadataRow(
                label: 'Build Date',
                value: info.buildDate,
                monoFamily: monoFamily,
              ),
              _MetadataRow(
                label: 'Platform',
                value: platform,
                monoFamily: monoFamily,
                valueKey: const Key('about-dialog-platform'),
              ),
              _MetadataRow(
                label: 'Local hugod',
                value: hugodVersion ?? 'Not connected',
                monoFamily: monoFamily,
                valueKey: const Key('about-dialog-hugod-version'),
              ),
              _MetadataRow(
                label: 'Connected API',
                value: apiVersionDisplay,
                monoFamily: monoFamily,
                valueKey: const Key('about-dialog-api-version'),
              ),
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 6),
                child: Row(
                  mainAxisAlignment: MainAxisAlignment.spaceBetween,
                  children: <Widget>[
                    Text(
                      'Fleet Parity',
                      style: TextStyle(
                        fontSize: tokens.typeCaptionSize,
                        color: tokens.inkSecondary,
                      ),
                    ),
                    HugoStatusPill(
                      key: const Key('about-dialog-parity'),
                      kind: parity.pillKind,
                      label: parity.label,
                    ),
                  ],
                ),
              ),
              const SizedBox(height: 16),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                alignment: WrapAlignment.spaceBetween,
                children: <Widget>[
                  HugoButton(
                    key: const Key('about-version-copy'),
                    label: _copied ? 'Copied' : 'Copy version info',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed: () => _handleCopy(diagnostics),
                  ),
                  HugoButton(
                    key: const Key('about-open-health'),
                    label: 'System Health',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.secondary,
                    onPressed: () {
                      Navigator.of(context, rootNavigator: true).maybePop();
                      final onOpenHealth = widget.onOpenHealth;
                      if (onOpenHealth != null) {
                        onOpenHealth();
                      } else {
                        GoRouter.maybeOf(context)?.go('/health');
                      }
                    },
                  ),
                  HugoButton(
                    key: const Key('about-dialog-close'),
                    label: 'Close',
                    size: HugoButtonSize.sm,
                    variant: HugoButtonVariant.ghost,
                    onPressed: () =>
                        Navigator.of(context, rootNavigator: true).maybePop(),
                  ),
                ],
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _MetadataRow extends StatelessWidget {
  const _MetadataRow({
    required this.label,
    required this.value,
    required this.monoFamily,
    this.valueKey,
  });

  final String label;
  final String value;
  final String monoFamily;
  final Key? valueKey;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return Container(
      padding: const EdgeInsets.symmetric(vertical: 6),
      decoration: BoxDecoration(
        border: Border(
          bottom: BorderSide(color: tokens.fillBorder, width: 1.0),
        ),
      ),
      child: Row(
        mainAxisAlignment: MainAxisAlignment.spaceBetween,
        children: <Widget>[
          Text(
            label,
            style: TextStyle(
              fontSize: tokens.typeCaptionSize,
              color: tokens.inkSecondary,
            ),
          ),
          const SizedBox(width: 12),
          Flexible(
            child: Text(
              value,
              key: valueKey,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontFamily: monoFamily,
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkPrimary,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// Presents [AboutHugoDialog] as a modal dialog on Desktop and Mobile.
Future<void> showAboutHugoDialog(
  BuildContext context, {
  UiBuildInfo? buildInfo,
  String? fleetVersion,
  bool? isUnreachable,
  String? hugodVersion,
  String? platformLabel,
  VoidCallback? onOpenHealth,
  Future<void> Function(String text)? onCopy,
}) {
  return showDialog<void>(
    context: context,
    builder: (BuildContext dialogContext) => AboutHugoDialog(
      buildInfo: buildInfo,
      fleetVersion: fleetVersion,
      isUnreachable: isUnreachable,
      hugodVersion: hugodVersion,
      platformLabel: platformLabel,
      onOpenHealth: onOpenHealth,
      onCopy: onCopy,
    ),
  );
}
