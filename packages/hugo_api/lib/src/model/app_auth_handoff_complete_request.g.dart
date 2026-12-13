// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'app_auth_handoff_complete_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AppAuthHandoffCompleteRequestCWProxy {
  AppAuthHandoffCompleteRequest accountId(String? accountId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffCompleteRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffCompleteRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffCompleteRequest call({String? accountId});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAppAuthHandoffCompleteRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAppAuthHandoffCompleteRequest.copyWith.fieldName(...)`
class _$AppAuthHandoffCompleteRequestCWProxyImpl
    implements _$AppAuthHandoffCompleteRequestCWProxy {
  const _$AppAuthHandoffCompleteRequestCWProxyImpl(this._value);

  final AppAuthHandoffCompleteRequest _value;

  @override
  AppAuthHandoffCompleteRequest accountId(String? accountId) =>
      this(accountId: accountId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffCompleteRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffCompleteRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffCompleteRequest call({
    Object? accountId = const $CopyWithPlaceholder(),
  }) {
    return AppAuthHandoffCompleteRequest(
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
    );
  }
}

extension $AppAuthHandoffCompleteRequestCopyWith
    on AppAuthHandoffCompleteRequest {
  /// Returns a callable class that can be used as follows: `instanceOfAppAuthHandoffCompleteRequest.copyWith(...)` or like so:`instanceOfAppAuthHandoffCompleteRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AppAuthHandoffCompleteRequestCWProxy get copyWith =>
      _$AppAuthHandoffCompleteRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AppAuthHandoffCompleteRequest _$AppAuthHandoffCompleteRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AppAuthHandoffCompleteRequest',
  json,
  ($checkedConvert) {
    final val = AppAuthHandoffCompleteRequest(
      accountId: $checkedConvert('account_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'accountId': 'account_id'},
);

Map<String, dynamic> _$AppAuthHandoffCompleteRequestToJson(
  AppAuthHandoffCompleteRequest instance,
) => <String, dynamic>{'account_id': ?instance.accountId};
