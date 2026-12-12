// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'chooser_account.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ChooserAccountCWProxy {
  ChooserAccount accountId(String accountId);

  ChooserAccount accountSlug(String? accountSlug);

  ChooserAccount userId(String userId);

  ChooserAccount email(String? email);

  ChooserAccount displayName(String? displayName);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChooserAccount(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChooserAccount(...).copyWith(id: 12, name: "My name")
  /// ````
  ChooserAccount call({
    String accountId,
    String? accountSlug,
    String userId,
    String? email,
    String? displayName,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfChooserAccount.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfChooserAccount.copyWith.fieldName(...)`
class _$ChooserAccountCWProxyImpl implements _$ChooserAccountCWProxy {
  const _$ChooserAccountCWProxyImpl(this._value);

  final ChooserAccount _value;

  @override
  ChooserAccount accountId(String accountId) => this(accountId: accountId);

  @override
  ChooserAccount accountSlug(String? accountSlug) =>
      this(accountSlug: accountSlug);

  @override
  ChooserAccount userId(String userId) => this(userId: userId);

  @override
  ChooserAccount email(String? email) => this(email: email);

  @override
  ChooserAccount displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChooserAccount(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChooserAccount(...).copyWith(id: 12, name: "My name")
  /// ````
  ChooserAccount call({
    Object? accountId = const $CopyWithPlaceholder(),
    Object? accountSlug = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
  }) {
    return ChooserAccount(
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      accountSlug: accountSlug == const $CopyWithPlaceholder()
          ? _value.accountSlug
          // ignore: cast_nullable_to_non_nullable
          : accountSlug as String?,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
    );
  }
}

extension $ChooserAccountCopyWith on ChooserAccount {
  /// Returns a callable class that can be used as follows: `instanceOfChooserAccount.copyWith(...)` or like so:`instanceOfChooserAccount.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ChooserAccountCWProxy get copyWith => _$ChooserAccountCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ChooserAccount _$ChooserAccountFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ChooserAccount',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['account_id', 'user_id']);
        final val = ChooserAccount(
          accountId: $checkedConvert('account_id', (v) => v as String),
          accountSlug: $checkedConvert('account_slug', (v) => v as String?),
          userId: $checkedConvert('user_id', (v) => v as String),
          email: $checkedConvert('email', (v) => v as String?),
          displayName: $checkedConvert('display_name', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'accountId': 'account_id',
        'accountSlug': 'account_slug',
        'userId': 'user_id',
        'displayName': 'display_name',
      },
    );

Map<String, dynamic> _$ChooserAccountToJson(ChooserAccount instance) =>
    <String, dynamic>{
      'account_id': instance.accountId,
      'account_slug': ?instance.accountSlug,
      'user_id': instance.userId,
      'email': ?instance.email,
      'display_name': ?instance.displayName,
    };
