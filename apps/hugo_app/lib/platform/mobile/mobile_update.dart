import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';

import '../build_info.dart';

/// Mobile store target for mandatory update intents (`CR-009`).
enum HugoMobileStorePlatform {
  ios('ios', 'Update in App Store'),
  android('android', 'Update on Google Play');

  const HugoMobileStorePlatform(this.wireName, this.actionLabel);

  final String wireName;
  final String actionLabel;
}

/// Native store update intent bridge (Google Play In-App Updates `IMMEDIATE`
/// on Android; `itms-apps://` / `https://apps.apple.com/...` on iOS).
abstract interface class HugoMobileUpdateAdapter {
  Future<bool> launchImmediateUpdate({
    required HugoMobileStorePlatform platform,
    required String updateUrl,
  });
  Future<bool> openReleaseNotes(String releaseNotesUrl);
}

class MethodChannelHugoMobileUpdateAdapter implements HugoMobileUpdateAdapter {
  MethodChannelHugoMobileUpdateAdapter({MethodChannel? channel})
      : _channel = channel ?? const MethodChannel('ai.hugo.app/mobile_update');

  final MethodChannel _channel;

  @override
  Future<bool> launchImmediateUpdate({
    required HugoMobileStorePlatform platform,
    required String updateUrl,
  }) async {
    final launched = await _channel.invokeMethod<bool>(
      'launchImmediateUpdate',
      <String, Object?>{
        'platform': platform.wireName,
        'mode': platform == HugoMobileStorePlatform.android
            ? 'play_immediate'
            : 'app_store_url',
        'update_url': updateUrl,
      },
    );
    return launched ?? false;
  }

  @override
  Future<bool> openReleaseNotes(String releaseNotesUrl) async {
    final opened = await _channel.invokeMethod<bool>(
      'openReleaseNotes',
      <String, Object?>{'url': releaseNotesUrl},
    );
    return opened ?? false;
  }
}

class FakeHugoMobileUpdateAdapter implements HugoMobileUpdateAdapter {
  final List<(HugoMobileStorePlatform, String)> launchedUpdates =
      <(HugoMobileStorePlatform, String)>[];
  final List<String> openedReleaseNotes = <String>[];
  bool shouldSucceed = true;

  @override
  Future<bool> launchImmediateUpdate({
    required HugoMobileStorePlatform platform,
    required String updateUrl,
  }) async {
    launchedUpdates.add((platform, updateUrl));
    return shouldSucceed;
  }

  @override
  Future<bool> openReleaseNotes(String releaseNotesUrl) async {
    openedReleaseNotes.add(releaseNotesUrl);
    return shouldSucceed;
  }
}

/// Server policy payload received from HTTP 426 / `X-Hugo-Client-Update: required`
/// or a high-priority `force_update` push notification.
@immutable
class HugoForceUpdateRequirement {
  const HugoForceUpdateRequirement({
    required this.minSupportedVersion,
    required this.updateUrl,
    this.releaseNotesUrl,
    this.message,
  });

  final String minSupportedVersion;
  final String updateUrl;
  final String? releaseNotesUrl;
  final String? message;
}

/// Coordinates mandatory mobile version enforcement and store update intents.
class HugoMobileUpdateController {
  HugoMobileUpdateController({
    required this.adapter,
    required this.platform,
    UiBuildInfo? buildInfo,
  }) : buildInfo = buildInfo ?? UiBuildInfo.fromEnvironment();

  final HugoMobileUpdateAdapter adapter;
  final HugoMobileStorePlatform platform;
  final UiBuildInfo buildInfo;

  HugoForceUpdateRequirement? _activeRequirement;
  HugoForceUpdateRequirement? get activeRequirement => _activeRequirement;
  bool get requiresImmediateUpdate => _activeRequirement != null;

  void enforceRequirement(HugoForceUpdateRequirement requirement) {
    _activeRequirement = requirement;
  }

  /// Evaluates HTTP response status/headers from `hugo-cloud` (`426 Upgrade Required`
  /// or `X-Hugo-Client-Update: required`).
  bool inspectServerResponse({
    required int statusCode,
    required Map<String, String> headers,
    String? fallbackUpdateUrl,
  }) {
    final normalized = <String, String>{
      for (final entry in headers.entries)
        entry.key.toLowerCase(): entry.value.trim(),
    };
    final updateHeader = normalized['x-hugo-client-update']?.toLowerCase();
    if (statusCode == 426 || updateHeader == 'required') {
      final minVer = normalized['x-hugo-min-version'] ?? 'latest';
      final url = normalized['x-hugo-update-url'] ??
          fallbackUpdateUrl ??
          (platform == HugoMobileStorePlatform.ios
              ? 'https://apps.apple.com/app/hugo'
              : 'https://play.google.com/store/apps/details?id=ai.hugo.app');
      _activeRequirement = HugoForceUpdateRequirement(
        minSupportedVersion: minVer,
        updateUrl: url,
        releaseNotesUrl: normalized['x-hugo-release-notes-url'],
      );
      return true;
    }
    return false;
  }

  Future<bool> triggerPlatformUpdate() async {
    final req = _activeRequirement;
    if (req == null) return false;
    return adapter.launchImmediateUpdate(
      platform: platform,
      updateUrl: req.updateUrl,
    );
  }

  Future<bool> openReleaseNotes() async {
    final notesUrl = _activeRequirement?.releaseNotesUrl;
    if (notesUrl == null || notesUrl.trim().isEmpty) return false;
    return adapter.openReleaseNotes(notesUrl);
  }
}

/// Non-dismissible full-screen force-update gate (`CR-009`, `AC_CR009_1`).
class ForceUpdateScreen extends StatefulWidget {
  const ForceUpdateScreen({
    super.key,
    required this.controller,
    required this.requirement,
  });

  final HugoMobileUpdateController controller;
  final HugoForceUpdateRequirement requirement;

  @override
  State<ForceUpdateScreen> createState() => _ForceUpdateScreenState();
}

class _ForceUpdateScreenState extends State<ForceUpdateScreen> {
  String _statusLabel = 'Update required';
  bool _launching = false;

  Future<void> _onUpdatePressed() async {
    setState(() {
      _launching = true;
      _statusLabel = 'Opening store update...';
    });
    widget.controller.enforceRequirement(widget.requirement);
    final ok = await widget.controller.triggerPlatformUpdate();
    if (!mounted) return;
    setState(() {
      _launching = false;
      _statusLabel = ok ? 'Store update launched' : 'Could not open store';
    });
  }

  @override
  Widget build(BuildContext context) {
    final notesUrl = widget.requirement.releaseNotesUrl;
    return PopScope(
      canPop: false,
      child: Scaffold(
        key: const Key('force-update-screen'),
        body: SafeArea(
          child: Center(
            child: Padding(
              padding: const EdgeInsets.all(24),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  const Icon(Icons.system_update, size: 56),
                  const SizedBox(height: 16),
                  const Text(
                    'Update HUGO to continue',
                    style: TextStyle(fontSize: 22, fontWeight: FontWeight.w700),
                    textAlign: TextAlign.center,
                  ),
                  const SizedBox(height: 8),
                  Text(
                    widget.requirement.message ??
                        'A required security and compatibility update is available.',
                    textAlign: TextAlign.center,
                  ),
                  const SizedBox(height: 12),
                  Text(
                    'Current: ${widget.controller.buildInfo.version} • Required: ${widget.requirement.minSupportedVersion}',
                    key: const Key('force-update-version-label'),
                    textAlign: TextAlign.center,
                  ),
                  const SizedBox(height: 8),
                  Text(
                    _statusLabel,
                    key: const Key('force-update-status-label'),
                  ),
                  const SizedBox(height: 20),
                  FilledButton(
                    key: const Key('force-update-action-btn'),
                    onPressed: _launching ? null : _onUpdatePressed,
                    child: Text(widget.controller.platform.actionLabel),
                  ),
                  if (notesUrl != null && notesUrl.trim().isNotEmpty) ...<Widget>[
                    const SizedBox(height: 12),
                    TextButton(
                      key: const Key('force-update-release-notes-link'),
                      onPressed: () {
                        widget.controller.enforceRequirement(widget.requirement);
                        widget.controller.openReleaseNotes();
                      },
                      child: const Text('View release notes'),
                    ),
                  ],
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
