import 'dart:convert';
import 'dart:typed_data';

import 'package:cryptography/cryptography.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_app/platform/update/updater.dart';

class _FakeSignatureVerifier implements DesktopUpdateSignatureVerifier {
  _FakeSignatureVerifier(this.result);

  final bool result;
  int calls = 0;

  @override
  Future<bool> verifyManifest({
    required Uint8List manifestBytes,
    required Uint8List signature,
    required Uint8List publicKey,
  }) async {
    calls += 1;
    return result;
  }
}

final Ed25519 _ed25519 = Ed25519();

class _MapBytesFetcher {
  _MapBytesFetcher(this._values);

  final Map<Uri, Uint8List> _values;
  int calls = 0;

  Future<Uint8List> call(Uri uri) async {
    calls += 1;
    final value = _values[uri];
    if (value == null) {
      throw StateError('missing fixture bytes for $uri');
    }
    return value;
  }
}

class _FakeBundleInstaller implements DesktopUpdateBundleInstaller {
  _FakeBundleInstaller({required this.uiVersion, required this.sidecarVersion});

  final String uiVersion;
  final String sidecarVersion;
  int stageCalls = 0;
  int activateCalls = 0;
  int rollbackCalls = 0;

  @override
  Future<StagedDesktopUpdate> stage({
    required DesktopUpdateFeed feed,
    required Uint8List bundleBytes,
  }) async {
    stageCalls += 1;
    return StagedDesktopUpdate(
      version: feed.version,
      uiVersion: uiVersion,
      sidecarVersion: sidecarVersion,
      description: 'bundle-bytes=${bundleBytes.length}',
    );
  }

  @override
  Future<void> activate(StagedDesktopUpdate staged) async {
    activateCalls += 1;
  }

  @override
  Future<void> rollback(StagedDesktopUpdate staged) async {
    rollbackCalls += 1;
  }
}

class _FakeHealthProbe implements DesktopUpdateHealthProbe {
  _FakeHealthProbe(this.snapshot);

  final DesktopUpdateHealthSnapshot snapshot;
  int calls = 0;

  @override
  Future<DesktopUpdateHealthSnapshot> probe({
    required String expectedVersion,
  }) async {
    calls += 1;
    return snapshot;
  }
}

DesktopUpdateFeed _buildFeed({
  required String version,
  required String platform,
  required String channel,
  required Uri bundleUrl,
  required Uint8List bundleBytes,
  required int rolloutPercent,
  required bool halted,
}) {
  final manifest = DesktopUpdateManifest(
    version: version,
    platform: platform,
    channel: channel,
    uiVersion: version,
    sidecarVersion: version,
    bundle: DesktopBundleArtifact(
      url: bundleUrl,
      sha256: sha256Hex(bundleBytes),
      format: 'bundle',
      bytes: bundleBytes.length,
    ),
  );
  final manifestBytes = Uint8List.fromList(
    utf8.encode(canonicalJson(manifest.toJson())),
  );

  return DesktopUpdateFeed(
    version: version,
    platform: platform,
    channel: channel,
    generatedAt: DateTime.utc(2026, 12, 12, 14, 0, 0),
    rolloutPercent: rolloutPercent,
    halted: halted,
    signingKey: base64Encode(List<int>.filled(32, 7)),
    manifestSha256: sha256Hex(manifestBytes),
    manifestSignature: base64Encode(List<int>.filled(64, 9)),
    manifest: manifest,
  );
}

Uint8List _encodeFeed(DesktopUpdateFeed feed) {
  return Uint8List.fromList(
    utf8.encode(
      jsonEncode(<String, Object?>{
        'version': feed.version,
        'platform': feed.platform,
        'channel': feed.channel,
        'generatedAt': feed.generatedAt.toIso8601String(),
        'rolloutPercent': feed.rolloutPercent,
        'halted': feed.halted,
        'signingKey': feed.signingKey,
        'manifestSha256': feed.manifestSha256,
        'manifestSignature': feed.manifestSignature,
        'manifest': feed.manifest.toJson(),
      }),
    ),
  );
}

Future<KeyPair> _deterministicEd25519KeyPair(int offset) {
  final seed = Uint8List.fromList(
    List<int>.generate(32, (int index) => (offset + index) & 0xff),
  );
  return _ed25519.newKeyPairFromSeed(seed);
}

Future<DesktopUpdateFeed> _buildSignedFeed({
  required KeyPair signingKeyPair,
  required String version,
  required String platform,
  required String channel,
  required Uri bundleUrl,
  required Uint8List bundleBytes,
  required int rolloutPercent,
  required bool halted,
  DesktopUpdateManifest? manifest,
  String? signingKeyOverride,
}) async {
  final resolvedManifest =
      manifest ??
      DesktopUpdateManifest(
        version: version,
        platform: platform,
        channel: channel,
        uiVersion: version,
        sidecarVersion: version,
        bundle: DesktopBundleArtifact(
          url: bundleUrl,
          sha256: sha256Hex(bundleBytes),
          format: 'bundle',
          bytes: bundleBytes.length,
        ),
      );
  final manifestBytes = Uint8List.fromList(
    utf8.encode(canonicalJson(resolvedManifest.toJson())),
  );
  final signature = await _ed25519.sign(manifestBytes, keyPair: signingKeyPair);
  final publicKey = await signingKeyPair.extractPublicKey() as SimplePublicKey;
  return DesktopUpdateFeed(
    version: version,
    platform: platform,
    channel: channel,
    generatedAt: DateTime.utc(2026, 12, 12, 14, 0, 0),
    rolloutPercent: rolloutPercent,
    halted: halted,
    signingKey: signingKeyOverride ?? base64Encode(publicKey.bytes),
    manifestSha256: sha256Hex(manifestBytes),
    manifestSignature: base64Encode(signature.bytes),
    manifest: resolvedManifest,
  );
}

UiBuildInfo _buildInfo(String version) => UiBuildInfo.resolve(
  version: version,
  baseVersion: '0.1.0',
  build: '60',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

void main() {
  group('PKG-UPDATE desktop staged updater', () {
    test('TestAC1: given rollout at 5 percent, when 1000 device ids are evaluated, then about 50 are offered the update', () {
      var matches = 0;
      for (var i = 0; i < 1000; i++) {
        if (isDeviceInRollout('device-$i', 5)) {
          matches += 1;
        }
      }

      expect(matches, inInclusiveRange(35, 65));
      expect(
        rolloutBucketForDeviceId('device-42'),
        equals(rolloutBucketForDeviceId('device-42')),
      );
    });

    test('TestAC2: given the feed is halted, when a device checks, then no update is offered', () async {
      final bundleUri = Uri.parse('https://updates.hugo.test/linux/bundle');
      final bundleBytes = Uint8List.fromList(utf8.encode('bundle-v2'));
      final feed = _buildFeed(
        version: '0.1.0.61.abcdef123',
        platform: 'linux',
        channel: 'dev',
        bundleUrl: bundleUri,
        bundleBytes: bundleBytes,
        rolloutPercent: 100,
        halted: true,
      );
      final feedUri = Uri.parse('https://updates.hugo.test/linux/feed.json');
      final fetcher = _MapBytesFetcher(<Uri, Uint8List>{
        feedUri: _encodeFeed(feed),
        bundleUri: bundleBytes,
      });
      final verifier = _FakeSignatureVerifier(true);
      final installer = _FakeBundleInstaller(
        uiVersion: feed.version,
        sidecarVersion: feed.version,
      );
      final healthProbe = _FakeHealthProbe(
        const DesktopUpdateHealthSnapshot(healthy: true),
      );

      final updater = DesktopUpdater(
        buildInfo: _buildInfo('0.1.0.60.123456789'),
        platform: 'linux',
        deviceId: 'device-halted',
        feedUri: feedUri,
        bytesFetcher: fetcher.call,
        signatureVerifier: verifier,
        bundleInstaller: installer,
        healthProbe: healthProbe,
      );

      final result = await updater.checkForUpdate();
      expect(result.status, equals(DesktopUpdateCheckStatus.halted));
      expect(verifier.calls, equals(0));
      expect(installer.stageCalls, equals(0));
    });

    test('real Ed25519: a trusted signing key with a valid signature offers the update', () async {
      final bundleUri = Uri.parse('https://updates.hugo.test/macos/bundle');
      final bundleBytes = Uint8List.fromList(utf8.encode('bundle-v2'));
      final signingKeyPair = await _deterministicEd25519KeyPair(11);
      final feed = await _buildSignedFeed(
        signingKeyPair: signingKeyPair,
        version: '0.1.0.61.abcdef123',
        platform: 'macos',
        channel: 'dev',
        bundleUrl: bundleUri,
        bundleBytes: bundleBytes,
        rolloutPercent: 100,
        halted: false,
      );
      final feedUri = Uri.parse('https://updates.hugo.test/macos/feed.json');
      final fetcher = _MapBytesFetcher(<Uri, Uint8List>{
        feedUri: _encodeFeed(feed),
        bundleUri: bundleBytes,
      });
      final installer = _FakeBundleInstaller(
        uiVersion: feed.version,
        sidecarVersion: feed.version,
      );

      final updater = DesktopUpdater(
        buildInfo: _buildInfo('0.1.0.60.123456789'),
        platform: 'macos',
        deviceId: 'device-signature-fail',
        feedUri: feedUri,
        bytesFetcher: fetcher.call,
        bundleInstaller: installer,
        healthProbe: _FakeHealthProbe(
          const DesktopUpdateHealthSnapshot(healthy: true),
        ),
        trustedSigningKeys: <String>{feed.signingKey},
      );

      final result = await updater.checkForUpdate();
      expect(result.status, equals(DesktopUpdateCheckStatus.available));
      expect(installer.stageCalls, equals(0));
    });

    test(
      'real Ed25519: a tampered manifest returns verificationFailed',
      () async {
        final bundleUri = Uri.parse('https://updates.hugo.test/macos/bundle');
        final bundleBytes = Uint8List.fromList(utf8.encode('bundle-v2'));
        final signingKeyPair = await _deterministicEd25519KeyPair(21);
        final feed = await _buildSignedFeed(
          signingKeyPair: signingKeyPair,
          version: '0.1.0.61.abcdef123',
          platform: 'macos',
          channel: 'dev',
          bundleUrl: bundleUri,
          bundleBytes: bundleBytes,
          rolloutPercent: 100,
          halted: false,
        );
        final tamperedManifest = DesktopUpdateManifest(
          version: feed.version,
          platform: feed.platform,
          channel: feed.channel,
          uiVersion: feed.version,
          sidecarVersion: feed.version,
          bundle: DesktopBundleArtifact(
            url: Uri.parse('https://updates.hugo.test/macos/evil-bundle'),
            sha256: feed.manifest.bundle.sha256,
            format: feed.manifest.bundle.format,
            bytes: feed.manifest.bundle.bytes,
          ),
        );
        final tamperedManifestBytes = Uint8List.fromList(
          utf8.encode(canonicalJson(tamperedManifest.toJson())),
        );
        final tamperedFeed = DesktopUpdateFeed(
          version: feed.version,
          platform: feed.platform,
          channel: feed.channel,
          generatedAt: feed.generatedAt,
          rolloutPercent: feed.rolloutPercent,
          halted: feed.halted,
          signingKey: feed.signingKey,
          manifestSha256: sha256Hex(tamperedManifestBytes),
          manifestSignature: feed.manifestSignature,
          manifest: tamperedManifest,
        );
        final feedUri = Uri.parse('https://updates.hugo.test/macos/feed.json');
        final fetcher = _MapBytesFetcher(<Uri, Uint8List>{
          feedUri: _encodeFeed(tamperedFeed),
          bundleUri: bundleBytes,
        });

        final updater = DesktopUpdater(
          buildInfo: _buildInfo('0.1.0.60.123456789'),
          platform: 'macos',
          deviceId: 'device-signature-tamper',
          feedUri: feedUri,
          bytesFetcher: fetcher.call,
          bundleInstaller: _FakeBundleInstaller(
            uiVersion: tamperedFeed.version,
            sidecarVersion: tamperedFeed.version,
          ),
          healthProbe: _FakeHealthProbe(
            const DesktopUpdateHealthSnapshot(healthy: true),
          ),
          trustedSigningKeys: <String>{feed.signingKey},
        );

        final result = await updater.checkForUpdate();
        expect(
          result.status,
          equals(DesktopUpdateCheckStatus.verificationFailed),
        );
        expect(
          result.reason,
          contains('manifest signature verification failed'),
        );
      },
    );

    test('real Ed25519: a valid signature from an untrusted key returns verificationFailed', () async {
      final bundleUri = Uri.parse('https://updates.hugo.test/macos/bundle');
      final bundleBytes = Uint8List.fromList(utf8.encode('bundle-v2'));
      final trustedKeyPair = await _deterministicEd25519KeyPair(31);
      final untrustedKeyPair = await _deterministicEd25519KeyPair(41);
      final trustedPublicKey =
          await trustedKeyPair.extractPublicKey() as SimplePublicKey;
      final feed = await _buildSignedFeed(
        signingKeyPair: untrustedKeyPair,
        version: '0.1.0.61.abcdef123',
        platform: 'macos',
        channel: 'dev',
        bundleUrl: bundleUri,
        bundleBytes: bundleBytes,
        rolloutPercent: 100,
        halted: false,
      );
      final feedUri = Uri.parse('https://updates.hugo.test/macos/feed.json');
      final fetcher = _MapBytesFetcher(<Uri, Uint8List>{
        feedUri: _encodeFeed(feed),
        bundleUri: bundleBytes,
      });
      final verifier = _FakeSignatureVerifier(true);

      final updater = DesktopUpdater(
        buildInfo: _buildInfo('0.1.0.60.123456789'),
        platform: 'macos',
        deviceId: 'device-signature-untrusted',
        feedUri: feedUri,
        bytesFetcher: fetcher.call,
        signatureVerifier: verifier,
        bundleInstaller: _FakeBundleInstaller(
          uiVersion: feed.version,
          sidecarVersion: feed.version,
        ),
        healthProbe: _FakeHealthProbe(
          const DesktopUpdateHealthSnapshot(healthy: true),
        ),
        trustedSigningKeys: <String>{base64Encode(trustedPublicKey.bytes)},
      );

      final result = await updater.checkForUpdate();
      expect(
        result.status,
        equals(DesktopUpdateCheckStatus.verificationFailed),
      );
      expect(result.reason, contains('not trusted'));
      expect(verifier.calls, equals(0));
    });

    test('TestAC3: at 100 percent rollout the updater stages the bundle, activates it, and rolls back when sidecar /healthz is unhealthy', () async {
      final bundleUri = Uri.parse('https://updates.hugo.test/windows/bundle');
      final bundleBytes = Uint8List.fromList(utf8.encode('bundle-v2'));
      final feed = _buildFeed(
        version: '0.1.0.61.abcdef123',
        platform: 'windows',
        channel: 'dev',
        bundleUrl: bundleUri,
        bundleBytes: bundleBytes,
        rolloutPercent: 100,
        halted: false,
      );
      final feedUri = Uri.parse('https://updates.hugo.test/windows/feed.json');
      final fetcher = _MapBytesFetcher(<Uri, Uint8List>{
        feedUri: _encodeFeed(feed),
        bundleUri: bundleBytes,
      });
      final verifier = _FakeSignatureVerifier(true);
      final installer = _FakeBundleInstaller(
        uiVersion: feed.version,
        sidecarVersion: feed.version,
      );
      final healthProbe = _FakeHealthProbe(
        const DesktopUpdateHealthSnapshot(
          healthy: false,
          version: '0.1.0.60.123456789',
          error: 'sidecar /healthz stayed on the previous version',
        ),
      );

      final updater = DesktopUpdater(
        buildInfo: _buildInfo('0.1.0.60.123456789'),
        platform: 'windows',
        deviceId: 'device-apply',
        feedUri: feedUri,
        bytesFetcher: fetcher.call,
        signatureVerifier: verifier,
        bundleInstaller: installer,
        healthProbe: healthProbe,
        trustedSigningKeys: <String>{feed.signingKey},
      );

      final check = await updater.checkForUpdate();
      expect(check.status, equals(DesktopUpdateCheckStatus.available));
      expect(check.feed, isNotNull);

      final apply = await updater.applyUpdate(check.feed!);
      expect(apply.status, equals(DesktopUpdateApplyStatus.rolledBack));
      expect(installer.stageCalls, equals(1));
      expect(installer.activateCalls, equals(1));
      expect(installer.rollbackCalls, equals(1));
      expect(healthProbe.calls, equals(1));
    });
  });
}
