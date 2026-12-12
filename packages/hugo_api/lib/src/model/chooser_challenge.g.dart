// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'chooser_challenge.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ChooserChallengeCWProxy {
  ChooserChallenge chooserTicket(String chooserTicket);

  ChooserChallenge expiresIn(int expiresIn);

  ChooserChallenge expiresAt(DateTime expiresAt);

  ChooserChallenge accounts(List<ChooserAccount> accounts);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChooserChallenge(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChooserChallenge(...).copyWith(id: 12, name: "My name")
  /// ````
  ChooserChallenge call({
    String chooserTicket,
    int expiresIn,
    DateTime expiresAt,
    List<ChooserAccount> accounts,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfChooserChallenge.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfChooserChallenge.copyWith.fieldName(...)`
class _$ChooserChallengeCWProxyImpl implements _$ChooserChallengeCWProxy {
  const _$ChooserChallengeCWProxyImpl(this._value);

  final ChooserChallenge _value;

  @override
  ChooserChallenge chooserTicket(String chooserTicket) =>
      this(chooserTicket: chooserTicket);

  @override
  ChooserChallenge expiresIn(int expiresIn) => this(expiresIn: expiresIn);

  @override
  ChooserChallenge expiresAt(DateTime expiresAt) => this(expiresAt: expiresAt);

  @override
  ChooserChallenge accounts(List<ChooserAccount> accounts) =>
      this(accounts: accounts);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChooserChallenge(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChooserChallenge(...).copyWith(id: 12, name: "My name")
  /// ````
  ChooserChallenge call({
    Object? chooserTicket = const $CopyWithPlaceholder(),
    Object? expiresIn = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? accounts = const $CopyWithPlaceholder(),
  }) {
    return ChooserChallenge(
      chooserTicket: chooserTicket == const $CopyWithPlaceholder()
          ? _value.chooserTicket
          // ignore: cast_nullable_to_non_nullable
          : chooserTicket as String,
      expiresIn: expiresIn == const $CopyWithPlaceholder()
          ? _value.expiresIn
          // ignore: cast_nullable_to_non_nullable
          : expiresIn as int,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
      accounts: accounts == const $CopyWithPlaceholder()
          ? _value.accounts
          // ignore: cast_nullable_to_non_nullable
          : accounts as List<ChooserAccount>,
    );
  }
}

extension $ChooserChallengeCopyWith on ChooserChallenge {
  /// Returns a callable class that can be used as follows: `instanceOfChooserChallenge.copyWith(...)` or like so:`instanceOfChooserChallenge.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ChooserChallengeCWProxy get copyWith => _$ChooserChallengeCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ChooserChallenge _$ChooserChallengeFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ChooserChallenge',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'chooser_ticket',
            'expires_in',
            'expires_at',
            'accounts',
          ],
        );
        final val = ChooserChallenge(
          chooserTicket: $checkedConvert('chooser_ticket', (v) => v as String),
          expiresIn: $checkedConvert('expires_in', (v) => (v as num).toInt()),
          expiresAt: $checkedConvert(
            'expires_at',
            (v) => DateTime.parse(v as String),
          ),
          accounts: $checkedConvert(
            'accounts',
            (v) => (v as List<dynamic>)
                .map((e) => ChooserAccount.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'chooserTicket': 'chooser_ticket',
        'expiresIn': 'expires_in',
        'expiresAt': 'expires_at',
      },
    );

Map<String, dynamic> _$ChooserChallengeToJson(ChooserChallenge instance) =>
    <String, dynamic>{
      'chooser_ticket': instance.chooserTicket,
      'expires_in': instance.expiresIn,
      'expires_at': instance.expiresAt.toIso8601String(),
      'accounts': instance.accounts.map((e) => e.toJson()).toList(),
    };
