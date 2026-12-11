import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

/// Build metadata stamped at compile time via `--dart-define` flags produced by
/// `apps/hugo_app/tool/buildinfo.dart` (wrapping `scripts/buildinfo.sh --json`).
@immutable
class UiBuildInfo {
  const UiBuildInfo({
    required this.version,
    required this.baseVersion,
    required this.build,
    required this.commit,
    required this.shortHash,
    required this.buildDate,
  });

  static const String defaultBaseVersion = '0.0.0';
  static const String defaultBuild = '0';
  static const String defaultCommit = 'unknown';
  static const String defaultShortHash = 'dev';
  static const String defaultBuildDate = 'unknown';
  static const int shortHashLength = 9;
  static const int versionPartsCount = 5;

  final String version;
  final String baseVersion;
  final String build;
  final String commit;
  final String shortHash;
  final String buildDate;

  /// Resolves build info from compile-time `--dart-define` values.
  ///
  /// When no defines are provided, resolves to `0.0.0.0.dev`.
  factory UiBuildInfo.fromEnvironment() {
    const version = String.fromEnvironment('HUGO_VERSION');
    const baseVersion = String.fromEnvironment('HUGO_BASE_VERSION');
    const build = String.fromEnvironment('HUGO_BUILD');
    const buildNumber = String.fromEnvironment('HUGO_BUILD_NUMBER');
    const commit = String.fromEnvironment('HUGO_COMMIT');
    const commitHash = String.fromEnvironment('HUGO_COMMIT_HASH');
    const shortHash = String.fromEnvironment('HUGO_SHORT_HASH');
    const buildDate = String.fromEnvironment('HUGO_BUILD_DATE');

    return UiBuildInfo.resolve(
      version: version,
      baseVersion: baseVersion,
      build: build.isNotEmpty ? build : buildNumber,
      commit: commit.isNotEmpty ? commit : commitHash,
      shortHash: shortHash,
      buildDate: buildDate,
    );
  }

  /// Resolves build info using the same composition rule as web
  /// (`docs/spec/VERSIONING.md` V2.3 / V8.7):
  /// - A 5-part stamped [version] is returned as-is.
  /// - Missing, 3-part, or `"dev"` [version] is composed as
  ///   `$baseVersion.$build.$shortHash`.
  /// - Unstamped defaults resolve to `0.0.0.0.dev`.
  factory UiBuildInfo.resolve({
    String? version,
    String? baseVersion,
    String? build,
    String? commit,
    String? shortHash,
    String? buildDate,
  }) {
    final resolvedBaseVersion = _nonEmpty(baseVersion) ?? defaultBaseVersion;
    final resolvedBuild = _nonEmpty(build) ?? defaultBuild;
    final resolvedCommit = _nonEmpty(commit) ?? defaultCommit;
    final resolvedShortHash =
        _nonEmpty(shortHash) ?? _deriveShortHash(resolvedCommit);
    final resolvedBuildDate = _nonEmpty(buildDate) ?? defaultBuildDate;

    final stamped = _nonEmpty(version);
    final resolvedVersion = (stamped != null && _isFivePartVersion(stamped))
        ? stamped
        : '$resolvedBaseVersion.$resolvedBuild.$resolvedShortHash';

    return UiBuildInfo(
      version: resolvedVersion,
      baseVersion: resolvedBaseVersion,
      build: resolvedBuild,
      commit: resolvedCommit,
      shortHash: resolvedShortHash,
      buildDate: resolvedBuildDate,
    );
  }

  static String? _nonEmpty(String? value) {
    if (value == null) return null;
    final trimmed = value.trim();
    if (trimmed.isEmpty || trimmed == 'unknown') return null;
    return trimmed;
  }

  static String _deriveShortHash(String commit) {
    if (commit == defaultCommit) return defaultShortHash;
    if (commit.length > shortHashLength) {
      return commit.substring(0, shortHashLength);
    }
    return commit;
  }

  static bool _isFivePartVersion(String value) {
    final parts = value.split('.');
    return parts.length == versionPartsCount &&
        parts.every((part) => part.isNotEmpty);
  }

  @override
  bool operator ==(Object other) {
    if (identical(this, other)) return true;
    return other is UiBuildInfo &&
        other.version == version &&
        other.baseVersion == baseVersion &&
        other.build == build &&
        other.commit == commit &&
        other.shortHash == shortHash &&
        other.buildDate == buildDate;
  }

  @override
  int get hashCode => Object.hash(
        version,
        baseVersion,
        build,
        commit,
        shortHash,
        buildDate,
      );

  @override
  String toString() =>
      'UiBuildInfo(version: $version, baseVersion: $baseVersion, '
      'build: $build, commit: $commit, shortHash: $shortHash, '
      'buildDate: $buildDate)';
}

/// Provides the active [UiBuildInfo] stamped at build time.
final buildInfoProvider = Provider<UiBuildInfo>(
  (ref) => UiBuildInfo.fromEnvironment(),
);
