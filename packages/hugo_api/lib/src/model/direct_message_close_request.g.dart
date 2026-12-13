// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_close_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageCloseRequestCWProxy {
  DirectMessageCloseRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageCloseRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageCloseRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageCloseRequest call({String? reason});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageCloseRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageCloseRequest.copyWith.fieldName(...)`
class _$DirectMessageCloseRequestCWProxyImpl
    implements _$DirectMessageCloseRequestCWProxy {
  const _$DirectMessageCloseRequestCWProxyImpl(this._value);

  final DirectMessageCloseRequest _value;

  @override
  DirectMessageCloseRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageCloseRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageCloseRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageCloseRequest call({
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageCloseRequest(
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $DirectMessageCloseRequestCopyWith on DirectMessageCloseRequest {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageCloseRequest.copyWith(...)` or like so:`instanceOfDirectMessageCloseRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageCloseRequestCWProxy get copyWith =>
      _$DirectMessageCloseRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageCloseRequest _$DirectMessageCloseRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('DirectMessageCloseRequest', json, ($checkedConvert) {
  final val = DirectMessageCloseRequest(
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$DirectMessageCloseRequestToJson(
  DirectMessageCloseRequest instance,
) => <String, dynamic>{'reason': ?instance.reason};
