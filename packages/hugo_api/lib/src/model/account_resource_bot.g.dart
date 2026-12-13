// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'account_resource_bot.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AccountResourceBotCWProxy {
  AccountResourceBot id(String id);

  AccountResourceBot name(String name);

  AccountResourceBot description(String? description);

  AccountResourceBot approvalMode(String? approvalMode);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountResourceBot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountResourceBot(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountResourceBot call({
    String id,
    String name,
    String? description,
    String? approvalMode,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAccountResourceBot.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAccountResourceBot.copyWith.fieldName(...)`
class _$AccountResourceBotCWProxyImpl implements _$AccountResourceBotCWProxy {
  const _$AccountResourceBotCWProxyImpl(this._value);

  final AccountResourceBot _value;

  @override
  AccountResourceBot id(String id) => this(id: id);

  @override
  AccountResourceBot name(String name) => this(name: name);

  @override
  AccountResourceBot description(String? description) =>
      this(description: description);

  @override
  AccountResourceBot approvalMode(String? approvalMode) =>
      this(approvalMode: approvalMode);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountResourceBot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountResourceBot(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountResourceBot call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? approvalMode = const $CopyWithPlaceholder(),
  }) {
    return AccountResourceBot(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      approvalMode: approvalMode == const $CopyWithPlaceholder()
          ? _value.approvalMode
          // ignore: cast_nullable_to_non_nullable
          : approvalMode as String?,
    );
  }
}

extension $AccountResourceBotCopyWith on AccountResourceBot {
  /// Returns a callable class that can be used as follows: `instanceOfAccountResourceBot.copyWith(...)` or like so:`instanceOfAccountResourceBot.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AccountResourceBotCWProxy get copyWith =>
      _$AccountResourceBotCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AccountResourceBot _$AccountResourceBotFromJson(Map<String, dynamic> json) =>
    $checkedCreate('AccountResourceBot', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['id', 'name']);
      final val = AccountResourceBot(
        id: $checkedConvert('id', (v) => v as String),
        name: $checkedConvert('name', (v) => v as String),
        description: $checkedConvert('description', (v) => v as String?),
        approvalMode: $checkedConvert('approval_mode', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'approvalMode': 'approval_mode'});

Map<String, dynamic> _$AccountResourceBotToJson(AccountResourceBot instance) =>
    <String, dynamic>{
      'id': instance.id,
      'name': instance.name,
      'description': ?instance.description,
      'approval_mode': ?instance.approvalMode,
    };
