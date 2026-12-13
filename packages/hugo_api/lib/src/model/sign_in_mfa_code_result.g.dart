// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'sign_in_mfa_code_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SignInMFACodeResultCWProxy {
  SignInMFACodeResult requestId(String requestId);

  SignInMFACodeResult strategy(String strategy);

  SignInMFACodeResult accepted(bool accepted);

  SignInMFACodeResult attempt(int attempt);

  SignInMFACodeResult attemptsRemaining(int attemptsRemaining);

  SignInMFACodeResult expiresAt(DateTime expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInMFACodeResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInMFACodeResult(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInMFACodeResult call({
    String requestId,
    String strategy,
    bool accepted,
    int attempt,
    int attemptsRemaining,
    DateTime expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSignInMFACodeResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSignInMFACodeResult.copyWith.fieldName(...)`
class _$SignInMFACodeResultCWProxyImpl implements _$SignInMFACodeResultCWProxy {
  const _$SignInMFACodeResultCWProxyImpl(this._value);

  final SignInMFACodeResult _value;

  @override
  SignInMFACodeResult requestId(String requestId) => this(requestId: requestId);

  @override
  SignInMFACodeResult strategy(String strategy) => this(strategy: strategy);

  @override
  SignInMFACodeResult accepted(bool accepted) => this(accepted: accepted);

  @override
  SignInMFACodeResult attempt(int attempt) => this(attempt: attempt);

  @override
  SignInMFACodeResult attemptsRemaining(int attemptsRemaining) =>
      this(attemptsRemaining: attemptsRemaining);

  @override
  SignInMFACodeResult expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInMFACodeResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInMFACodeResult(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInMFACodeResult call({
    Object? requestId = const $CopyWithPlaceholder(),
    Object? strategy = const $CopyWithPlaceholder(),
    Object? accepted = const $CopyWithPlaceholder(),
    Object? attempt = const $CopyWithPlaceholder(),
    Object? attemptsRemaining = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return SignInMFACodeResult(
      requestId: requestId == const $CopyWithPlaceholder()
          ? _value.requestId
          // ignore: cast_nullable_to_non_nullable
          : requestId as String,
      strategy: strategy == const $CopyWithPlaceholder()
          ? _value.strategy
          // ignore: cast_nullable_to_non_nullable
          : strategy as String,
      accepted: accepted == const $CopyWithPlaceholder()
          ? _value.accepted
          // ignore: cast_nullable_to_non_nullable
          : accepted as bool,
      attempt: attempt == const $CopyWithPlaceholder()
          ? _value.attempt
          // ignore: cast_nullable_to_non_nullable
          : attempt as int,
      attemptsRemaining: attemptsRemaining == const $CopyWithPlaceholder()
          ? _value.attemptsRemaining
          // ignore: cast_nullable_to_non_nullable
          : attemptsRemaining as int,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
    );
  }
}

extension $SignInMFACodeResultCopyWith on SignInMFACodeResult {
  /// Returns a callable class that can be used as follows: `instanceOfSignInMFACodeResult.copyWith(...)` or like so:`instanceOfSignInMFACodeResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SignInMFACodeResultCWProxy get copyWith =>
      _$SignInMFACodeResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SignInMFACodeResult _$SignInMFACodeResultFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SignInMFACodeResult',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'request_id',
            'strategy',
            'accepted',
            'attempt',
            'attempts_remaining',
            'expires_at',
          ],
        );
        final val = SignInMFACodeResult(
          requestId: $checkedConvert('request_id', (v) => v as String),
          strategy: $checkedConvert('strategy', (v) => v as String),
          accepted: $checkedConvert('accepted', (v) => v as bool),
          attempt: $checkedConvert('attempt', (v) => (v as num).toInt()),
          attemptsRemaining: $checkedConvert(
            'attempts_remaining',
            (v) => (v as num).toInt(),
          ),
          expiresAt: $checkedConvert(
            'expires_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'requestId': 'request_id',
        'attemptsRemaining': 'attempts_remaining',
        'expiresAt': 'expires_at',
      },
    );

Map<String, dynamic> _$SignInMFACodeResultToJson(
  SignInMFACodeResult instance,
) => <String, dynamic>{
  'request_id': instance.requestId,
  'strategy': instance.strategy,
  'accepted': instance.accepted,
  'attempt': instance.attempt,
  'attempts_remaining': instance.attemptsRemaining,
  'expires_at': instance.expiresAt.toIso8601String(),
};
