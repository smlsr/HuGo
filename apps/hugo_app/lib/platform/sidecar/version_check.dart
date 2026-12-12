import 'package:meta/meta.dart';

import '../build_info.dart';

/// Parsed first three numeric version components (`Major.Minor.Rel`) of a HUGO
/// 5-part (`Major.Minor.Rel.Build.Hash`) or 3-part (`Major.Minor.Rel`) version.
@immutable
class SidecarLineVersion {
  const SidecarLineVersion({
    required this.major,
    required this.minor,
    required this.rel,
  });

  static final RegExp _uintSegment = RegExp(r'^\d+$');

  final int major;
  final int minor;
  final int rel;

  String get canonical => '$major.$minor.$rel';

  /// Parses [raw] and extracts its first three numeric components.
  ///
  /// Returns `null` when [raw] is empty, `"dev"`, `"unreachable"`, or does not
  /// start with three non-negative integer segments separated by `.`.
  static SidecarLineVersion? tryParse(String? raw) {
    if (raw == null) return null;
    final trimmed = raw.trim();
    if (trimmed.isEmpty) return null;

    final parts = trimmed.split('.');
    if (parts.length < 3) return null;
    for (var i = 0; i < 3; i++) {
      if (!_uintSegment.hasMatch(parts[i])) {
        return null;
      }
    }
    final major = int.tryParse(parts[0]);
    final minor = int.tryParse(parts[1]);
    final rel = int.tryParse(parts[2]);
    if (major == null || minor == null || rel == null) {
      return null;
    }
    return SidecarLineVersion(major: major, minor: minor, rel: rel);
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is SidecarLineVersion &&
          other.major == major &&
          other.minor == minor &&
          other.rel == rel;

  @override
  int get hashCode => Object.hash(major, minor, rel);

  @override
  String toString() => canonical;
}

/// Classification produced by [checkSidecarVersion].
enum SidecarVersionStatus {
  compatible,
  mismatch,
  invalidDaemonVersion,
  invalidAppVersion,
}

/// Result of validating a local `hugod` daemon version against the app's build
/// version. A daemon is accepted only when its first three version parts
/// (`Major.Minor.Rel`) exactly match the app's first three version parts.
@immutable
class SidecarVersionCheckResult {
  const SidecarVersionCheckResult({
    required this.status,
    required this.appVersion,
    required this.daemonVersion,
    this.appLine,
    this.daemonLine,
    this.reason,
    this.updatePrompt,
  });

  final SidecarVersionStatus status;
  final String appVersion;
  final String? daemonVersion;
  final SidecarLineVersion? appLine;
  final SidecarLineVersion? daemonLine;
  final String? reason;
  final String? updatePrompt;

  bool get isCompatible => status == SidecarVersionStatus.compatible;
  bool get requiresUpdatePrompt => status == SidecarVersionStatus.mismatch;

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is SidecarVersionCheckResult &&
          other.status == status &&
          other.appVersion == appVersion &&
          other.daemonVersion == daemonVersion &&
          other.appLine == appLine &&
          other.daemonLine == daemonLine &&
          other.reason == reason &&
          other.updatePrompt == updatePrompt;

  @override
  int get hashCode => Object.hash(
        status,
        appVersion,
        daemonVersion,
        appLine,
        daemonLine,
        reason,
        updatePrompt,
      );

  @override
  String toString() =>
      'SidecarVersionCheckResult(status: $status, app: $appVersion, '
      'daemon: $daemonVersion, reason: $reason)';
}

/// Resolves the authoritative daemon version from `/healthz` header and body.
///
/// If both [headerVersion] (`X-Hugo-Version`) and [bodyVersion] are non-empty
/// and disagree, returns `null` so the supervisor refuses an inconsistent daemon.
String? extractDaemonVersion({
  String? headerVersion,
  String? bodyVersion,
}) {
  final header = headerVersion?.trim();
  final body = bodyVersion?.trim();
  final hasHeader = header != null && header.isNotEmpty;
  final hasBody = body != null && body.isNotEmpty;
  if (hasHeader && hasBody) {
    return header == body ? header : null;
  }
  if (hasHeader) return header;
  if (hasBody) return body;
  return null;
}

/// Compares the first three version parts (`Major.Minor.Rel`) of [appVersion]
/// and [daemonVersion].
///
/// Refuses any daemon whose first three parts differ from the app or cannot be
/// parsed, returning a user-facing [SidecarVersionCheckResult.updatePrompt] on
/// version mismatch.
SidecarVersionCheckResult checkSidecarVersion({
  required String appVersion,
  required String? daemonVersion,
}) {
  final appLine = SidecarLineVersion.tryParse(appVersion);
  if (appLine == null) {
    return SidecarVersionCheckResult(
      status: SidecarVersionStatus.invalidAppVersion,
      appVersion: appVersion,
      daemonVersion: daemonVersion,
      reason: 'App version "$appVersion" is missing Major.Minor.Rel parts.',
    );
  }

  final normalizedDaemon = daemonVersion?.trim();
  final daemonLine = SidecarLineVersion.tryParse(normalizedDaemon);
  if (daemonLine == null || normalizedDaemon == null) {
    return SidecarVersionCheckResult(
      status: SidecarVersionStatus.invalidDaemonVersion,
      appVersion: appVersion,
      daemonVersion: normalizedDaemon,
      appLine: appLine,
      reason:
          'Local hugod reported an invalid or missing version (${normalizedDaemon ?? 'empty'}).',
    );
  }

  if (appLine != daemonLine) {
    return SidecarVersionCheckResult(
      status: SidecarVersionStatus.mismatch,
      appVersion: appVersion,
      daemonVersion: normalizedDaemon,
      appLine: appLine,
      daemonLine: daemonLine,
      reason:
          'Local hugod line ${daemonLine.canonical} does not match app line ${appLine.canonical}.',
      updatePrompt:
          'Update required: local hugod is v$normalizedDaemon '
          '(expected ${appLine.canonical}.x). Update HUGO or restart the '
          'local daemon to use local mode.',
    );
  }

  return SidecarVersionCheckResult(
    status: SidecarVersionStatus.compatible,
    appVersion: appVersion,
    daemonVersion: normalizedDaemon,
    appLine: appLine,
    daemonLine: daemonLine,
  );
}

/// Convenience wrapper accepting the build-stamped [UiBuildInfo].
SidecarVersionCheckResult checkSidecarBuildInfo({
  required UiBuildInfo appBuildInfo,
  required String? daemonVersion,
}) {
  return checkSidecarVersion(
    appVersion: appBuildInfo.version,
    daemonVersion: daemonVersion,
  );
}
