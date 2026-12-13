// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'choose_account_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ChooseAccountRequestCWProxy {
  ChooseAccountRequest chooserTicket(String? chooserTicket);

  ChooseAccountRequest accountId(String? accountId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChooseAccountRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChooseAccountRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ChooseAccountRequest call({String? chooserTicket, String? accountId});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfChooseAccountRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfChooseAccountRequest.copyWith.fieldName(...)`
class _$ChooseAccountRequestCWProxyImpl
    implements _$ChooseAccountRequestCWProxy {
  const _$ChooseAccountRequestCWProxyImpl(this._value);

  final ChooseAccountRequest _value;

  @override
  ChooseAccountRequest chooserTicket(String? chooserTicket) =>
      this(chooserTicket: chooserTicket);

  @override
  ChooseAccountRequest accountId(String? accountId) =>
      this(accountId: accountId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChooseAccountRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChooseAccountRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ChooseAccountRequest call({
    Object? chooserTicket = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
  }) {
    return ChooseAccountRequest(
      chooserTicket: chooserTicket == const $CopyWithPlaceholder()
          ? _value.chooserTicket
          // ignore: cast_nullable_to_non_nullable
          : chooserTicket as String?,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
    );
  }
}

extension $ChooseAccountRequestCopyWith on ChooseAccountRequest {
  /// Returns a callable class that can be used as follows: `instanceOfChooseAccountRequest.copyWith(...)` or like so:`instanceOfChooseAccountRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ChooseAccountRequestCWProxy get copyWith =>
      _$ChooseAccountRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ChooseAccountRequest _$ChooseAccountRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ChooseAccountRequest',
  json,
  ($checkedConvert) {
    final val = ChooseAccountRequest(
      chooserTicket: $checkedConvert('chooser_ticket', (v) => v as String?),
      accountId: $checkedConvert('account_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'chooserTicket': 'chooser_ticket',
    'accountId': 'account_id',
  },
);

Map<String, dynamic> _$ChooseAccountRequestToJson(
  ChooseAccountRequest instance,
) => <String, dynamic>{
  'chooser_ticket': ?instance.chooserTicket,
  'account_id': ?instance.accountId,
};
