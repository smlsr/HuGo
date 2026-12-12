import 'dart:async';

import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../data/api_provider.dart';
import '../data/repos/auth_repository.dart';
import 'logging.dart';

/// Authentication state for the Flutter app shell.
enum AuthStatus {
  signedOut,
  signedIn,
}

/// Immutable shell authentication state bound to [AuthTokenStore] and
/// [sessionExpiredCounterProvider].
@immutable
class AuthState {
  const AuthState.signedOut()
      : status = AuthStatus.signedOut,
        accountId = '',
        userId = null,
        displayName = null;

  const AuthState.signedIn({
    required this.accountId,
    this.userId,
    this.displayName,
  }) : status = AuthStatus.signedIn;

  final AuthStatus status;
  final String accountId;
  final String? userId;
  final String? displayName;

  bool get isSignedIn => status == AuthStatus.signedIn;

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is AuthState &&
          other.status == status &&
          other.accountId == accountId &&
          other.userId == userId &&
          other.displayName == displayName;

  @override
  int get hashCode => Object.hash(status, accountId, userId, displayName);

  @override
  String toString() =>
      'AuthState(status: $status, accountId: $accountId, hasUser: ${userId != null})';
}

/// Riverpod controller tracking whether the user is signed in, reacting to
/// token store updates and 401 session expiry signals without storing or
/// logging raw credentials.
class AuthStateController extends Notifier<AuthState> {
  StreamSubscription<AuthSessionTokens?>? _tokenSub;
  int _generation = 0;

  @override
  AuthState build() {
    var disposed = false;
    final buildGen = ++_generation;
    final tokenStore = ref.watch(authTokenStoreProvider);
    final emitter = ref.read(hugoShellEventEmitterProvider);

    _tokenSub?.cancel();
    _tokenSub = tokenStore.changes.listen((AuthSessionTokens? tokens) {
      if (disposed || !ref.mounted) return;
      _generation += 1;
      _applyTokens(tokens);
    });

    ref.listen<int>(sessionExpiredCounterProvider, (int? prev, int next) {
      if (disposed || !ref.mounted) return;
      if (prev != null && next > prev) {
        _generation += 1;
        final priorAccount = state.accountId;
        state = const AuthState.signedOut();
        ref.read(activeAccountIdProvider.notifier).clear();
        emitter.warn(
          msg: 'session expired; redirecting to login',
          outcome: 'auth_session_expired',
          accountId: priorAccount,
        );
      }
    });

    ref.onDispose(() {
      disposed = true;
      _generation += 1;
      _tokenSub?.cancel();
      _tokenSub = null;
    });

    unawaited(() async {
      final existing = await tokenStore.read();
      if (disposed || !ref.mounted || _generation != buildGen) return;
      if (existing != null && existing.accessToken.isNotEmpty) {
        _applyTokens(existing);
      }
    }());

    return const AuthState.signedOut();
  }

  void _applyTokens(AuthSessionTokens? tokens) {
    if (tokens == null || tokens.accessToken.isEmpty) {
      state = const AuthState.signedOut();
      return;
    }
    final acct = tokens.accountId ?? ref.read(activeAccountIdProvider) ?? '';
    if (acct.isNotEmpty) {
      ref.read(activeAccountIdProvider.notifier).setAccountId(acct);
    }
    state = AuthState.signedIn(accountId: acct);
  }

  void signIn({
    required String accountId,
    String? userId,
    String? displayName,
  }) {
    _generation += 1;
    if (accountId.isNotEmpty) {
      ref.read(activeAccountIdProvider.notifier).setAccountId(accountId);
    }
    state = AuthState.signedIn(
      accountId: accountId,
      userId: userId,
      displayName: displayName,
    );
    ref.read(hugoShellEventEmitterProvider).info(
          msg: 'user signed in to shell',
          outcome: 'auth_signed_in',
          accountId: accountId,
        );
  }

  void signOut() {
    _generation += 1;
    final priorAccount = state.accountId;
    state = const AuthState.signedOut();
    ref.read(activeAccountIdProvider.notifier).clear();
    ref.read(hugoShellEventEmitterProvider).info(
          msg: 'user signed out of shell',
          outcome: 'auth_signed_out',
          accountId: priorAccount,
        );
  }
}

final authStateProvider = NotifierProvider<AuthStateController, AuthState>(
  AuthStateController.new,
);

/// Single Casbin `(obj, act)` capability requirement (`AUTH-TENANCY.md` §5).
@immutable
class PermissionRequirement {
  const PermissionRequirement(this.obj, this.act);

  final String obj;
  final String act;

  String get key => '$obj:$act';

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is PermissionRequirement &&
          other.obj == obj &&
          other.act == act;

  @override
  int get hashCode => Object.hash(obj, act);

  @override
  String toString() => 'PermissionRequirement($obj:$act)';
}

/// Capability set decoded strictly from `GET /api/v1/me/permissions`.
///
/// The UI checks `(obj, act)` capabilities from Casbin — never user roles.
@immutable
class ShellPermissions {
  const ShellPermissions._(this._allowed);

  factory ShellPermissions.empty() => const ShellPermissions._(<String>{});

  factory ShellPermissions.fromPairs(Iterable<PermissionRequirement> grants) {
    final set = <String>{};
    for (final grant in grants) {
      final obj = grant.obj.trim().toLowerCase();
      final act = grant.act.trim().toLowerCase();
      if (obj.isNotEmpty && act.isNotEmpty) {
        set.add('$obj:$act');
      }
    }
    return ShellPermissions._(Set<String>.unmodifiable(set));
  }

  /// Parses `GET /api/v1/me/permissions` payloads into normalized `obj:act`
  /// capability grants.
  ///
  /// Accepts the Casbin permission response shapes emitted by `AUTH-ENFORCER`:
  /// - `{"permissions": [{"obj": "bot", "act": "read", "allow": true}, ...]}`
  /// - `{"permissions": ["bot:read", "approval:read"]}`
  /// - `{"permissions": {"bot:read": true, "audit:read": false}}`
  /// - `{"permissions": {"bot": ["read", "write"]}}`
  /// - equivalent envelopes under `grants`, `allowed`, `items`, or top-level keys.
  factory ShellPermissions.fromPayload(Map<String, Object?> payload) {
    final allowed = <String>{};
    final denied = <String>{};

    void record(String rawObj, String rawAct, {required bool allow}) {
      final obj = rawObj.trim().toLowerCase();
      final act = rawAct.trim().toLowerCase();
      if (obj.isEmpty || act.isEmpty) return;
      final token = '$obj:$act';
      if (allow) {
        allowed.add(token);
      } else {
        denied.add(token);
      }
    }

    void recordToken(String raw, {bool allow = true}) {
      final trimmed = raw.trim();
      final sep = trimmed.indexOf(':');
      if (sep <= 0 || sep == trimmed.length - 1) return;
      record(
        trimmed.substring(0, sep),
        trimmed.substring(sep + 1),
        allow: allow,
      );
    }

    void consumeValue(Object? value) {
      if (value is List) {
        for (final entry in value) {
          if (entry is String) {
            recordToken(entry);
          } else if (entry is Map) {
            final obj = (entry['obj'] ??
                    entry['object'] ??
                    entry['resource'] ??
                    '')
                .toString();
            final act = (entry['act'] ?? entry['action'] ?? '').toString();
            final allowField = entry['allow'] ?? entry['allowed'];
            final effectField = entry['eft'] ?? entry['effect'];
            var isAllow = true;
            if (allowField is bool) {
              isAllow = allowField;
            } else if (effectField is String) {
              isAllow = effectField.trim().toLowerCase() != 'deny';
            }
            if (obj.isNotEmpty && act.isNotEmpty) {
              record(obj, act, allow: isAllow);
            } else if (entry['permission'] is String) {
              recordToken(entry['permission'] as String, allow: isAllow);
            }
          }
        }
      } else if (value is Map) {
        for (final entry in value.entries) {
          final key = entry.key.toString();
          final val = entry.value;
          if (val is bool) {
            if (key.contains(':')) {
              recordToken(key, allow: val);
            }
          } else if (val is List) {
            for (final act in val) {
              if (act is String) {
                record(key, act, allow: true);
              }
            }
          } else if (val is Map) {
            for (final actEntry in val.entries) {
              if (actEntry.value is bool) {
                record(
                  key,
                  actEntry.key.toString(),
                  allow: actEntry.value as bool,
                );
              }
            }
          }
        }
      }
    }

    const wrapperKeys = <String>['permissions', 'grants', 'allowed', 'items'];
    var foundWrapper = false;
    for (final key in wrapperKeys) {
      if (payload.containsKey(key)) {
        foundWrapper = true;
        consumeValue(payload[key]);
      }
    }

    if (!foundWrapper) {
      consumeValue(payload);
    }

    // Explicit deny overrides allow (matching Casbin deny-override model).
    allowed.removeAll(denied);
    return ShellPermissions._(Set<String>.unmodifiable(allowed));
  }

  final Set<String> _allowed;

  bool get isEmpty => _allowed.isEmpty;

  Set<String> get grants => _allowed;

  /// Returns `true` if Casbin granted `(obj, act)` (including wildcards).
  bool can(String obj, String act) {
    final normObj = obj.trim().toLowerCase();
    final normAct = act.trim().toLowerCase();
    if (normObj.isEmpty || normAct.isEmpty) return false;
    return _allowed.contains('$normObj:$normAct') ||
        _allowed.contains('$normObj:*') ||
        _allowed.contains('*:$normAct') ||
        _allowed.contains('*:*');
  }

  bool allows(PermissionRequirement requirement) =>
      can(requirement.obj, requirement.act);

  /// Returns `true` when [requirements] is empty or at least one capability is
  /// granted.
  bool allowsAny(Iterable<PermissionRequirement> requirements) {
    var hasAny = false;
    for (final req in requirements) {
      hasAny = true;
      if (allows(req)) return true;
    }
    return !hasAny;
  }

  /// Returns `true` when every capability in [requirements] is granted.
  bool allowsAll(Iterable<PermissionRequirement> requirements) {
    for (final req in requirements) {
      if (!allows(req)) return false;
    }
    return true;
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is ShellPermissions &&
          other._allowed.length == _allowed.length &&
          other._allowed.containsAll(_allowed);

  @override
  int get hashCode => Object.hashAllUnordered(_allowed);
}

/// Fetches the signed-in caller's Casbin capability set via
/// `AuthRepository.getMyPermissions()` (`GET /api/v1/me/permissions`).
///
/// When signed out, returns [ShellPermissions.empty] without making an HTTP
/// request.
final shellPermissionsProvider = FutureProvider<ShellPermissions>((ref) async {
  final auth = ref.watch(authStateProvider);
  if (!auth.isSignedIn) {
    return ShellPermissions.empty();
  }
  final payload = await ref.watch(authRepositoryProvider).getMyPermissions();
  return ShellPermissions.fromPayload(payload);
});

/// Hides (or disables via [disabledFallback]) UI actions when
/// `getMyPermissions` does not allow `(obj, act)`.
class PermissionGate extends ConsumerWidget {
  const PermissionGate({
    super.key,
    required this.obj,
    required this.act,
    required this.child,
    this.disabledFallback,
  });

  final String obj;
  final String act;
  final Widget child;
  final Widget? disabledFallback;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final permissionsAsync = ref.watch(shellPermissionsProvider);
    final allowed = permissionsAsync.maybeWhen(
      data: (ShellPermissions perms) => perms.can(obj, act),
      orElse: () => false,
    );
    if (allowed) return child;
    return disabledFallback ?? const SizedBox.shrink();
  }
}
