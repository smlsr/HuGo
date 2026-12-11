// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'webhook_endpoint.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$WebhookEndpointCWProxy {
  WebhookEndpoint id(String? id);

  WebhookEndpoint routineId(String? routineId);

  WebhookEndpoint createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `WebhookEndpoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// WebhookEndpoint(...).copyWith(id: 12, name: "My name")
  /// ````
  WebhookEndpoint call({String? id, String? routineId, DateTime? createdAt});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfWebhookEndpoint.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfWebhookEndpoint.copyWith.fieldName(...)`
class _$WebhookEndpointCWProxyImpl implements _$WebhookEndpointCWProxy {
  const _$WebhookEndpointCWProxyImpl(this._value);

  final WebhookEndpoint _value;

  @override
  WebhookEndpoint id(String? id) => this(id: id);

  @override
  WebhookEndpoint routineId(String? routineId) => this(routineId: routineId);

  @override
  WebhookEndpoint createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `WebhookEndpoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// WebhookEndpoint(...).copyWith(id: 12, name: "My name")
  /// ````
  WebhookEndpoint call({
    Object? id = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return WebhookEndpoint(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $WebhookEndpointCopyWith on WebhookEndpoint {
  /// Returns a callable class that can be used as follows: `instanceOfWebhookEndpoint.copyWith(...)` or like so:`instanceOfWebhookEndpoint.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$WebhookEndpointCWProxy get copyWith => _$WebhookEndpointCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

WebhookEndpoint _$WebhookEndpointFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'WebhookEndpoint',
      json,
      ($checkedConvert) {
        final val = WebhookEndpoint(
          id: $checkedConvert('id', (v) => v as String?),
          routineId: $checkedConvert('routine_id', (v) => v as String?),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {'routineId': 'routine_id', 'createdAt': 'created_at'},
    );

Map<String, dynamic> _$WebhookEndpointToJson(WebhookEndpoint instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'routine_id': ?instance.routineId,
      'created_at': ?instance.createdAt?.toIso8601String(),
    };
