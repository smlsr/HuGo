import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:crypto/crypto.dart';
import 'package:cryptography/cryptography.dart';
import 'package:meta/meta.dart';

import '../build_info.dart';

/// Fetches UTF-8 or binary bytes for update metadata and bundle artifacts.
typedef UpdateBytesFetcher = Future<Uint8List> Function(Uri uri);

const String _trustedSigningKeysEnvironment = String.fromEnvironment(
  'HUGO_UPDATE_TRUSTED_KEYS',
  defaultValue: '',
);

/// Parses a comma-delimited list of base64-encoded raw Ed25519 public keys from
/// `--dart-define=HUGO_UPDATE_TRUSTED_KEYS=...`.
Set<String> trustedSigningKeysFromEnvironment({String? rawValue}) {
  final source = rawValue ?? _trustedSigningKeysEnvironment;
  if (source.trim().isEmpty) {
    return const <String>{};
  }

  final keys = <String>{};
  for (final part in source.split(',')) {
    final normalized = part.trim();
    if (normalized.isEmpty) {
      continue;
    }
    _decodeEd25519PublicKey(normalized);
    keys.add(normalized);
  }
  return Set<String>.unmodifiable(keys);
}

/// Canonical JSON encoding used for manifest digesting and signing.
String canonicalJson(Object? value) => jsonEncode(_canonicalizeJson(value));

Object? _canonicalizeJson(Object? value) {
  if (value is Map) {
    final entries =
        value.entries
            .map((MapEntry<dynamic, dynamic> entry) {
              return MapEntry<String, Object?>(
                entry.key.toString(),
                _canonicalizeJson(entry.value),
              );
            })
            .toList(growable: false)
          ..sort(
            (MapEntry<String, Object?> a, MapEntry<String, Object?> b) =>
                a.key.compareTo(b.key),
          );

    return <String, Object?>{
      for (final entry in entries) entry.key: entry.value,
    };
  }
  if (value is List) {
    return value.map<Object?>(_canonicalizeJson).toList(growable: false);
  }
  return value;
}

String sha256Hex(List<int> bytes) => sha256.convert(bytes).toString();

int rolloutBucketForDeviceId(String deviceId) {
  final digest = sha256.convert(utf8.encode(deviceId.trim())).bytes;
  final value =
      (digest[0] << 24) | (digest[1] << 16) | (digest[2] << 8) | digest[3];
  return value.abs() % 100;
}

bool isDeviceInRollout(String deviceId, int rolloutPercent) {
  if (rolloutPercent <= 0) return false;
  if (rolloutPercent >= 100) return true;
  return rolloutBucketForDeviceId(deviceId) < rolloutPercent;
}

@immutable
class DesktopBundleArtifact {
  const DesktopBundleArtifact({
    required this.url,
    required this.sha256,
    required this.format,
    this.bytes,
  });

  factory DesktopBundleArtifact.fromJson(Map<String, dynamic> json) {
    return DesktopBundleArtifact(
      url: Uri.parse(_requiredString(json, 'url')),
      sha256: _requiredSha256(json, 'sha256'),
      format: _requiredString(json, 'format'),
      bytes: _optionalInt(json['bytes']),
    );
  }

  final Uri url;
  final String sha256;
  final String format;
  final int? bytes;

  Map<String, Object?> toJson() => <String, Object?>{
    'url': url.toString(),
    'sha256': sha256,
    'format': format,
    if (bytes != null) 'bytes': bytes,
  };
}

@immutable
class DesktopUpdateManifest {
  const DesktopUpdateManifest({
    required this.version,
    required this.platform,
    required this.channel,
    required this.uiVersion,
    required this.sidecarVersion,
    required this.bundle,
  });

  factory DesktopUpdateManifest.fromJson(Map<String, dynamic> json) {
    return DesktopUpdateManifest(
      version: _requiredString(json, 'version'),
      platform: _requiredString(json, 'platform'),
      channel: _requiredString(json, 'channel'),
      uiVersion: _requiredString(json, 'uiVersion'),
      sidecarVersion: _requiredString(json, 'sidecarVersion'),
      bundle: DesktopBundleArtifact.fromJson(_requiredMap(json, 'bundle')),
    );
  }

  final String version;
  final String platform;
  final String channel;
  final String uiVersion;
  final String sidecarVersion;
  final DesktopBundleArtifact bundle;

  Map<String, Object?> toJson() => <String, Object?>{
    'version': version,
    'platform': platform,
    'channel': channel,
    'uiVersion': uiVersion,
    'sidecarVersion': sidecarVersion,
    'bundle': bundle.toJson(),
  };
}

@immutable
class DesktopUpdateFeed {
  const DesktopUpdateFeed({
    required this.version,
    required this.platform,
    required this.channel,
    required this.generatedAt,
    required this.rolloutPercent,
    required this.halted,
    required this.signingKey,
    required this.manifestSha256,
    required this.manifestSignature,
    required this.manifest,
  });

  factory DesktopUpdateFeed.fromBytes(List<int> bytes) {
    final decoded = jsonDecode(utf8.decode(bytes));
    if (decoded is! Map<String, dynamic>) {
      throw const FormatException('update feed must decode to a JSON object');
    }
    return DesktopUpdateFeed.fromJson(decoded);
  }

  factory DesktopUpdateFeed.fromJson(Map<String, dynamic> json) {
    return DesktopUpdateFeed(
      version: _requiredString(json, 'version'),
      platform: _requiredString(json, 'platform'),
      channel: _requiredString(json, 'channel'),
      generatedAt: DateTime.parse(_requiredString(json, 'generatedAt')).toUtc(),
      rolloutPercent: _requiredRolloutPercent(json['rolloutPercent']),
      halted: _requiredBool(json, 'halted'),
      signingKey: _requiredBase64(json, 'signingKey'),
      manifestSha256: _requiredSha256(json, 'manifestSha256'),
      manifestSignature: _requiredBase64(json, 'manifestSignature'),
      manifest: DesktopUpdateManifest.fromJson(_requiredMap(json, 'manifest')),
    );
  }

  final String version;
  final String platform;
  final String channel;
  final DateTime generatedAt;
  final int rolloutPercent;
  final bool halted;
  final String signingKey;
  final String manifestSha256;
  final String manifestSignature;
  final DesktopUpdateManifest manifest;

  Uint8List canonicalManifestBytes() {
    return Uint8List.fromList(utf8.encode(canonicalJson(manifest.toJson())));
  }
}

enum DesktopUpdateCheckStatus {
  available,
  upToDate,
  halted,
  outOfRollout,
  invalidFeed,
  verificationFailed,
}

@immutable
class DesktopUpdateCheckResult {
  const DesktopUpdateCheckResult({
    required this.status,
    required this.rolloutBucket,
    this.feed,
    this.reason,
  });

  final DesktopUpdateCheckStatus status;
  final int rolloutBucket;
  final DesktopUpdateFeed? feed;
  final String? reason;

  bool get isAvailable => status == DesktopUpdateCheckStatus.available;
}

enum DesktopUpdateApplyStatus { applied, rolledBack, installFailed }

@immutable
class DesktopUpdateApplyResult {
  const DesktopUpdateApplyResult({
    required this.status,
    required this.version,
    this.reason,
  });

  final DesktopUpdateApplyStatus status;
  final String version;
  final String? reason;
}

/// Verifies the detached Ed25519 signature over the canonical manifest bytes.
abstract interface class DesktopUpdateSignatureVerifier {
  Future<bool> verifyManifest({
    required Uint8List manifestBytes,
    required Uint8List signature,
    required Uint8List publicKey,
  });
}

class Ed25519SignatureVerifier implements DesktopUpdateSignatureVerifier {
  const Ed25519SignatureVerifier({this.cryptography});

  final Cryptography? cryptography;

  @override
  Future<bool> verifyManifest({
    required Uint8List manifestBytes,
    required Uint8List signature,
    required Uint8List publicKey,
  }) {
    final algorithm = (cryptography ?? Cryptography.instance).ed25519();
    return algorithm.verify(
      manifestBytes,
      signature: Signature(
        signature,
        publicKey: SimplePublicKey(publicKey, type: KeyPairType.ed25519),
      ),
    );
  }
}

/// Mutable staging handle returned by a platform-specific installer.
@immutable
class StagedDesktopUpdate {
  const StagedDesktopUpdate({
    required this.version,
    required this.uiVersion,
    required this.sidecarVersion,
    this.description = '',
  });

  final String version;
  final String uiVersion;
  final String sidecarVersion;
  final String description;
}

/// Stages and atomically activates a desktop bundle containing both UI and
/// `hugod` sidecar bits.
abstract interface class DesktopUpdateBundleInstaller {
  Future<StagedDesktopUpdate> stage({
    required DesktopUpdateFeed feed,
    required Uint8List bundleBytes,
  });

  Future<void> activate(StagedDesktopUpdate staged);

  Future<void> rollback(StagedDesktopUpdate staged);
}

@immutable
class DesktopUpdateHealthSnapshot {
  const DesktopUpdateHealthSnapshot({
    required this.healthy,
    this.version,
    this.error,
  });

  final bool healthy;
  final String? version;
  final String? error;
}

/// Probes the freshly activated sidecar and confirms it serves the new version.
abstract interface class DesktopUpdateHealthProbe {
  Future<DesktopUpdateHealthSnapshot> probe({required String expectedVersion});
}

class HttpUpdateBytesFetcher {
  const HttpUpdateBytesFetcher();

  Future<Uint8List> call(Uri uri) async {
    if (uri.scheme == 'file') {
      return Uint8List.fromList(await File.fromUri(uri).readAsBytes());
    }

    final client = HttpClient();
    try {
      final request = await client.getUrl(uri);
      request.headers.set(HttpHeaders.acceptHeader, 'application/json');
      final response = await request.close();
      if (response.statusCode != HttpStatus.ok) {
        throw HttpException(
          'update fetch failed: HTTP ${response.statusCode}',
          uri: uri,
        );
      }
      final bytes = await response.fold<BytesBuilder>(
        BytesBuilder(copy: false),
        (BytesBuilder builder, List<int> chunk) => builder..add(chunk),
      );
      return bytes.takeBytes();
    } finally {
      client.close(force: true);
    }
  }
}

/// Core staged desktop updater policy for rollout checks, manifest verification,
/// bundle download, atomic activation, and rollback on failed `/healthz`.
class DesktopUpdater {
  DesktopUpdater({
    required this.buildInfo,
    required this.platform,
    required this.deviceId,
    required this.feedUri,
    DesktopUpdateSignatureVerifier? signatureVerifier,
    required this.bundleInstaller,
    required this.healthProbe,
    Set<String>? trustedSigningKeys,
    UpdateBytesFetcher? bytesFetcher,
  }) : bytesFetcher = bytesFetcher ?? const HttpUpdateBytesFetcher().call,
       signatureVerifier =
           signatureVerifier ?? const Ed25519SignatureVerifier(),
       trustedSigningKeys = Set<String>.unmodifiable(
         trustedSigningKeys ?? trustedSigningKeysFromEnvironment(),
       );

  final UiBuildInfo buildInfo;
  final String platform;
  final String deviceId;
  final Uri feedUri;
  final UpdateBytesFetcher bytesFetcher;
  final DesktopUpdateSignatureVerifier signatureVerifier;
  final DesktopUpdateBundleInstaller bundleInstaller;
  final DesktopUpdateHealthProbe healthProbe;
  final Set<String> trustedSigningKeys;

  Future<DesktopUpdateCheckResult> checkForUpdate() async {
    final bucket = rolloutBucketForDeviceId(deviceId);

    final DesktopUpdateFeed feed;
    try {
      feed = DesktopUpdateFeed.fromBytes(await bytesFetcher(feedUri));
    } on Object catch (error) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.invalidFeed,
        rolloutBucket: bucket,
        reason: error.toString(),
      );
    }

    final manifestReason = _validateFeed(feed);
    if (manifestReason != null) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.invalidFeed,
        rolloutBucket: bucket,
        feed: feed,
        reason: manifestReason,
      );
    }

    if (!_isNewerVersion(feed.version, buildInfo.version)) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.upToDate,
        rolloutBucket: bucket,
        feed: feed,
      );
    }

    if (feed.halted) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.halted,
        rolloutBucket: bucket,
        feed: feed,
      );
    }

    if (!isDeviceInRollout(deviceId, feed.rolloutPercent)) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.outOfRollout,
        rolloutBucket: bucket,
        feed: feed,
      );
    }

    if (trustedSigningKeys.isEmpty) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.verificationFailed,
        rolloutBucket: bucket,
        feed: feed,
        reason: 'no trusted Ed25519 signing keys are configured',
      );
    }
    if (!trustedSigningKeys.contains(feed.signingKey)) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.verificationFailed,
        rolloutBucket: bucket,
        feed: feed,
        reason: 'feed signing key is not trusted',
      );
    }

    final manifestBytes = feed.canonicalManifestBytes();
    final bool signatureOk;
    try {
      signatureOk = await signatureVerifier.verifyManifest(
        manifestBytes: manifestBytes,
        signature: _decodeEd25519Signature(feed.manifestSignature),
        publicKey: _decodeEd25519PublicKey(feed.signingKey),
      );
    } on Object catch (error) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.verificationFailed,
        rolloutBucket: bucket,
        feed: feed,
        reason: error.toString(),
      );
    }
    if (!signatureOk) {
      return DesktopUpdateCheckResult(
        status: DesktopUpdateCheckStatus.verificationFailed,
        rolloutBucket: bucket,
        feed: feed,
        reason: 'manifest signature verification failed',
      );
    }

    return DesktopUpdateCheckResult(
      status: DesktopUpdateCheckStatus.available,
      rolloutBucket: bucket,
      feed: feed,
    );
  }

  Future<DesktopUpdateApplyResult> applyUpdate(DesktopUpdateFeed feed) async {
    StagedDesktopUpdate? staged;
    try {
      final bundleBytes = await bytesFetcher(feed.manifest.bundle.url);
      final bundleSha = sha256Hex(bundleBytes);
      if (bundleSha != feed.manifest.bundle.sha256) {
        return DesktopUpdateApplyResult(
          status: DesktopUpdateApplyStatus.installFailed,
          version: feed.version,
          reason:
              'bundle sha256 mismatch: expected ${feed.manifest.bundle.sha256}, got $bundleSha',
        );
      }

      staged = await bundleInstaller.stage(
        feed: feed,
        bundleBytes: bundleBytes,
      );
      if (staged.version != feed.version ||
          staged.uiVersion != feed.version ||
          staged.sidecarVersion != feed.version) {
        final rollbackError = await _rollbackSafely(
          staged,
          context:
              'staged versions must match ${feed.version} for both UI and sidecar',
        );
        return DesktopUpdateApplyResult(
          status: DesktopUpdateApplyStatus.installFailed,
          version: feed.version,
          reason:
              rollbackError ??
              'staged versions must match ${feed.version} for both UI and sidecar',
        );
      }

      await bundleInstaller.activate(staged);
      final health = await healthProbe.probe(expectedVersion: feed.version);
      if (!health.healthy || health.version != feed.version) {
        final rollbackError = await _rollbackSafely(
          staged,
          context:
              health.error ??
              'sidecar /healthz did not report ${feed.version} after activation',
        );
        if (rollbackError != null) {
          return DesktopUpdateApplyResult(
            status: DesktopUpdateApplyStatus.installFailed,
            version: feed.version,
            reason: rollbackError,
          );
        }
        return DesktopUpdateApplyResult(
          status: DesktopUpdateApplyStatus.rolledBack,
          version: feed.version,
          reason:
              health.error ??
              'sidecar /healthz did not report ${feed.version} after activation',
        );
      }
      return DesktopUpdateApplyResult(
        status: DesktopUpdateApplyStatus.applied,
        version: feed.version,
      );
    } on Object catch (error) {
      if (staged != null) {
        final rollbackError = await _rollbackSafely(
          staged,
          context: error.toString(),
        );
        if (rollbackError != null) {
          return DesktopUpdateApplyResult(
            status: DesktopUpdateApplyStatus.installFailed,
            version: feed.version,
            reason: rollbackError,
          );
        }
      }
      return DesktopUpdateApplyResult(
        status: DesktopUpdateApplyStatus.installFailed,
        version: feed.version,
        reason: error.toString(),
      );
    }
  }

  String? _validateFeed(DesktopUpdateFeed feed) {
    if (feed.platform != platform) {
      return 'feed platform ${feed.platform} does not match updater platform $platform';
    }
    if (feed.manifest.version != feed.version) {
      return 'manifest version ${feed.manifest.version} does not match feed version ${feed.version}';
    }
    if (feed.manifest.platform != feed.platform) {
      return 'manifest platform ${feed.manifest.platform} does not match feed platform ${feed.platform}';
    }
    if (feed.manifest.channel != feed.channel) {
      return 'manifest channel ${feed.manifest.channel} does not match feed channel ${feed.channel}';
    }
    if (feed.manifest.uiVersion != feed.version ||
        feed.manifest.sidecarVersion != feed.version) {
      return 'manifest must keep UI and sidecar on ${feed.version}';
    }

    try {
      _decodeEd25519PublicKey(feed.signingKey);
      _decodeEd25519Signature(feed.manifestSignature);
    } on FormatException catch (error) {
      return error.message;
    }

    final manifestSha = sha256Hex(feed.canonicalManifestBytes());
    if (manifestSha != feed.manifestSha256) {
      return 'manifest sha256 mismatch: expected ${feed.manifestSha256}, got $manifestSha';
    }

    return null;
  }

  Future<String?> _rollbackSafely(
    StagedDesktopUpdate staged, {
    required String context,
  }) async {
    try {
      await bundleInstaller.rollback(staged);
      return null;
    } on Object catch (error) {
      return 'rollback failed after "$context": $error';
    }
  }
}

@immutable
class DesktopBuildVersion {
  const DesktopBuildVersion({
    required this.major,
    required this.minor,
    required this.rel,
    required this.build,
    required this.shortHash,
  });

  factory DesktopBuildVersion.parse(String raw) {
    final parts = raw.trim().split('.');
    if (parts.length != 5) {
      throw FormatException('expected 5-part version, got: $raw');
    }
    final major = int.parse(parts[0]);
    final minor = int.parse(parts[1]);
    final rel = int.parse(parts[2]);
    final build = int.parse(parts[3]);
    final shortHash = parts[4].trim();
    if (shortHash.isEmpty) {
      throw FormatException('shortHash is empty in version: $raw');
    }
    return DesktopBuildVersion(
      major: major,
      minor: minor,
      rel: rel,
      build: build,
      shortHash: shortHash,
    );
  }

  final int major;
  final int minor;
  final int rel;
  final int build;
  final String shortHash;

  int compareTo(DesktopBuildVersion other) {
    if (major != other.major) return major.compareTo(other.major);
    if (minor != other.minor) return minor.compareTo(other.minor);
    if (rel != other.rel) return rel.compareTo(other.rel);
    if (build != other.build) return build.compareTo(other.build);
    return shortHash.compareTo(other.shortHash);
  }
}

bool _isNewerVersion(String candidate, String current) {
  try {
    final next = DesktopBuildVersion.parse(candidate);
    final now = DesktopBuildVersion.parse(current);
    return next.compareTo(now) > 0;
  } on FormatException {
    return candidate.trim() != current.trim();
  }
}

Map<String, dynamic> _requiredMap(Map<String, dynamic> json, String key) {
  final value = json[key];
  if (value is! Map<String, dynamic>) {
    throw FormatException('missing or invalid "$key" object');
  }
  return value;
}

String _requiredString(Map<String, dynamic> json, String key) {
  final value = json[key];
  if (value is! String || value.trim().isEmpty) {
    throw FormatException('missing or empty "$key"');
  }
  return value.trim();
}

String _requiredSha256(Map<String, dynamic> json, String key) {
  final value = _requiredString(json, key).toLowerCase();
  if (!RegExp(r'^[0-9a-f]{64}$').hasMatch(value)) {
    throw FormatException('invalid sha256 for "$key": $value');
  }
  return value;
}

String _requiredBase64(Map<String, dynamic> json, String key) {
  final value = _requiredString(json, key);
  _decodeBase64(value);
  return value;
}

Uint8List _decodeBase64(String value) {
  try {
    return Uint8List.fromList(base64Decode(value));
  } on FormatException catch (error) {
    throw FormatException('invalid base64 payload: $error');
  }
}

Uint8List _decodeEd25519PublicKey(String value) {
  final bytes = _decodeBase64(value);
  if (bytes.length != 32) {
    throw const FormatException(
      'Ed25519 public keys must be base64-encoded 32-byte values',
    );
  }
  return bytes;
}

Uint8List _decodeEd25519Signature(String value) {
  final bytes = _decodeBase64(value);
  if (bytes.length != 64) {
    throw const FormatException(
      'Ed25519 signatures must be base64-encoded 64-byte values',
    );
  }
  return bytes;
}

bool _requiredBool(Map<String, dynamic> json, String key) {
  final value = json[key];
  if (value is! bool) {
    throw FormatException('missing or invalid "$key" bool');
  }
  return value;
}

int _requiredRolloutPercent(Object? value) {
  final percent = _optionalInt(value);
  if (percent == null || percent < 0 || percent > 100) {
    throw FormatException(
      'rolloutPercent must be an integer between 0 and 100',
    );
  }
  return percent;
}

int? _optionalInt(Object? value) {
  if (value == null) return null;
  if (value is int) return value;
  if (value is num) return value.toInt();
  return int.tryParse(value.toString());
}
