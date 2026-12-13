import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

/// Supported user-verification methods for unlocking the HUGO Credential Vault.
enum HugoVaultUnlockMethod {
  biometric('biometric'),
  passkey('passkey');

  const HugoVaultUnlockMethod(this.wireName);

  final String wireName;
}

/// Result returned by native BiometricPrompt / LocalAuthentication / Passkey.
@immutable
class HugoVaultAuthResult {
  const HugoVaultAuthResult({
    required this.authenticated,
    required this.method,
    this.assertionId,
    this.errorCode,
  });

  final bool authenticated;
  final HugoVaultUnlockMethod method;
  final String? assertionId;
  final String? errorCode;
}

/// Native bridge for Face ID / Touch ID / Android BiometricPrompt and Passkey.
abstract interface class HugoBiometricPasskeyAdapter {
  Future<bool> isBiometricAvailable();
  Future<bool> isPasskeyAvailable();
  Future<HugoVaultAuthResult> authenticateBiometric({required String reason});
  Future<HugoVaultAuthResult> authenticatePasskey({
    required String rpId,
    required String challenge,
  });
}

class MethodChannelHugoBiometricPasskeyAdapter
    implements HugoBiometricPasskeyAdapter {
  MethodChannelHugoBiometricPasskeyAdapter({MethodChannel? channel})
      : _channel =
            channel ?? const MethodChannel('ai.hugo.app/biometric_vault');

  final MethodChannel _channel;

  @override
  Future<bool> isBiometricAvailable() async {
    return (await _channel.invokeMethod<bool>('isBiometricAvailable')) ?? false;
  }

  @override
  Future<bool> isPasskeyAvailable() async {
    return (await _channel.invokeMethod<bool>('isPasskeyAvailable')) ?? false;
  }

  @override
  Future<HugoVaultAuthResult> authenticateBiometric({
    required String reason,
  }) async {
    final res = await _channel.invokeMapMethod<String, Object?>(
      'authenticateBiometric',
      <String, Object?>{'reason': reason},
    );
    return HugoVaultAuthResult(
      authenticated: res?['authenticated'] == true,
      method: HugoVaultUnlockMethod.biometric,
      assertionId: res?['assertion_id'] as String?,
      errorCode: res?['error_code'] as String?,
    );
  }

  @override
  Future<HugoVaultAuthResult> authenticatePasskey({
    required String rpId,
    required String challenge,
  }) async {
    final res = await _channel.invokeMapMethod<String, Object?>(
      'authenticatePasskey',
      <String, Object?>{'rp_id': rpId, 'challenge': challenge},
    );
    return HugoVaultAuthResult(
      authenticated: res?['authenticated'] == true,
      method: HugoVaultUnlockMethod.passkey,
      assertionId: res?['assertion_id'] as String?,
      errorCode: res?['error_code'] as String?,
    );
  }
}

class FakeHugoBiometricPasskeyAdapter implements HugoBiometricPasskeyAdapter {
  FakeHugoBiometricPasskeyAdapter({
    this.biometricAvailable = true,
    this.passkeyAvailable = true,
    this.biometricSucceeds = true,
    this.passkeySucceeds = true,
  });

  bool biometricAvailable;
  bool passkeyAvailable;
  bool biometricSucceeds;
  bool passkeySucceeds;
  int biometricCalls = 0;
  int passkeyCalls = 0;

  @override
  Future<bool> isBiometricAvailable() async => biometricAvailable;

  @override
  Future<bool> isPasskeyAvailable() async => passkeyAvailable;

  @override
  Future<HugoVaultAuthResult> authenticateBiometric({
    required String reason,
  }) async {
    biometricCalls += 1;
    return HugoVaultAuthResult(
      authenticated: biometricSucceeds,
      method: HugoVaultUnlockMethod.biometric,
      assertionId: biometricSucceeds ? 'bio-$biometricCalls' : null,
      errorCode: biometricSucceeds ? null : 'user_cancelled',
    );
  }

  @override
  Future<HugoVaultAuthResult> authenticatePasskey({
    required String rpId,
    required String challenge,
  }) async {
    passkeyCalls += 1;
    return HugoVaultAuthResult(
      authenticated: passkeySucceeds,
      method: HugoVaultUnlockMethod.passkey,
      assertionId: passkeySucceeds ? 'pk-$passkeyCalls' : null,
      errorCode: passkeySucceeds ? null : 'passkey_rejected',
    );
  }
}

/// Manages Biometric & Passkey unlock sessions for the Credential Vault with
/// automatic idle lock TTL, lock-epoch race prevention, and immediate lock on sign-out.
class HugoBiometricVaultController {
  HugoBiometricVaultController({
    required this.adapter,
    this.unlockTtl = const Duration(minutes: 5),
    DateTime Function()? clock,
  }) : _clock = clock ?? DateTime.now;

  final HugoBiometricPasskeyAdapter adapter;
  final Duration unlockTtl;
  final DateTime Function() _clock;

  DateTime? _unlockedUntil;
  HugoVaultUnlockMethod? _lastMethod;
  int _lockEpoch = 0;

  bool get isUnlocked {
    final until = _unlockedUntil;
    if (until == null) return false;
    if (!_clock().toUtc().isBefore(until)) {
      _unlockedUntil = null;
      return false;
    }
    return true;
  }

  HugoVaultUnlockMethod? get lastUnlockMethod => isUnlocked ? _lastMethod : null;

  /// Attempts biometric unlock first (when available), falling back to Passkey
  /// when biometrics are unavailable or explicitly requested. If `lock()` is
  /// called while authentication is in flight, the stale auth result is
  /// discarded so logout/backgrounding cannot be raced open.
  Future<HugoVaultAuthResult> unlock({
    required String rpId,
    required String challenge,
    String reason = 'Unlock HUGO Credential Vault',
    bool preferPasskey = false,
  }) async {
    final capturedEpoch = _lockEpoch;
    HugoVaultAuthResult result;
    if (!preferPasskey && await adapter.isBiometricAvailable()) {
      result = await adapter.authenticateBiometric(reason: reason);
    } else if (await adapter.isPasskeyAvailable()) {
      result = await adapter.authenticatePasskey(
        rpId: rpId,
        challenge: challenge,
      );
    } else {
      result = const HugoVaultAuthResult(
        authenticated: false,
        method: HugoVaultUnlockMethod.biometric,
        errorCode: 'authenticator_unavailable',
      );
    }

    if (_lockEpoch != capturedEpoch) {
      return HugoVaultAuthResult(
        authenticated: false,
        method: result.method,
        errorCode: 'lock_interrupted',
      );
    }

    if (result.authenticated) {
      _unlockedUntil = _clock().toUtc().add(unlockTtl);
      _lastMethod = result.method;
    } else {
      lock();
    }
    return result;
  }

  /// Locks the vault immediately (called on background timeout or logout).
  void lock() {
    _lockEpoch += 1;
    _unlockedUntil = null;
    _lastMethod = null;
  }
}
