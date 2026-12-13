// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'kv_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KVPutRequestCWProxy {
  KVPutRequest value(Object? value);

  KVPutRequest valueType(KVValueType valueType);

  KVPutRequest ttlSeconds(int? ttlSeconds);

  KVPutRequest expectedVersion(int? expectedVersion);

  KVPutRequest pinned(bool? pinned);

  KVPutRequest tags(List<String>? tags);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KVPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KVPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  KVPutRequest call({
    Object? value,
    KVValueType valueType,
    int? ttlSeconds,
    int? expectedVersion,
    bool? pinned,
    List<String>? tags,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKVPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKVPutRequest.copyWith.fieldName(...)`
class _$KVPutRequestCWProxyImpl implements _$KVPutRequestCWProxy {
  const _$KVPutRequestCWProxyImpl(this._value);

  final KVPutRequest _value;

  @override
  KVPutRequest value(Object? value) => this(value: value);

  @override
  KVPutRequest valueType(KVValueType valueType) => this(valueType: valueType);

  @override
  KVPutRequest ttlSeconds(int? ttlSeconds) => this(ttlSeconds: ttlSeconds);

  @override
  KVPutRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  KVPutRequest pinned(bool? pinned) => this(pinned: pinned);

  @override
  KVPutRequest tags(List<String>? tags) => this(tags: tags);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KVPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KVPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  KVPutRequest call({
    Object? value = const $CopyWithPlaceholder(),
    Object? valueType = const $CopyWithPlaceholder(),
    Object? ttlSeconds = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
    Object? pinned = const $CopyWithPlaceholder(),
    Object? tags = const $CopyWithPlaceholder(),
  }) {
    return KVPutRequest(
      value: value == const $CopyWithPlaceholder()
          ? _value.value
          // ignore: cast_nullable_to_non_nullable
          : value as Object?,
      valueType: valueType == const $CopyWithPlaceholder()
          ? _value.valueType
          // ignore: cast_nullable_to_non_nullable
          : valueType as KVValueType,
      ttlSeconds: ttlSeconds == const $CopyWithPlaceholder()
          ? _value.ttlSeconds
          // ignore: cast_nullable_to_non_nullable
          : ttlSeconds as int?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
      pinned: pinned == const $CopyWithPlaceholder()
          ? _value.pinned
          // ignore: cast_nullable_to_non_nullable
          : pinned as bool?,
      tags: tags == const $CopyWithPlaceholder()
          ? _value.tags
          // ignore: cast_nullable_to_non_nullable
          : tags as List<String>?,
    );
  }
}

extension $KVPutRequestCopyWith on KVPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfKVPutRequest.copyWith(...)` or like so:`instanceOfKVPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KVPutRequestCWProxy get copyWith => _$KVPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KVPutRequest _$KVPutRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'KVPutRequest',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['value', 'value_type']);
        final val = KVPutRequest(
          value: $checkedConvert('value', (v) => v),
          valueType: $checkedConvert(
            'value_type',
            (v) => $enumDecode(_$KVValueTypeEnumMap, v),
          ),
          ttlSeconds: $checkedConvert(
            'ttl_seconds',
            (v) => (v as num?)?.toInt(),
          ),
          expectedVersion: $checkedConvert(
            'expected_version',
            (v) => (v as num?)?.toInt(),
          ),
          pinned: $checkedConvert('pinned', (v) => v as bool?),
          tags: $checkedConvert(
            'tags',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'valueType': 'value_type',
        'ttlSeconds': 'ttl_seconds',
        'expectedVersion': 'expected_version',
      },
    );

Map<String, dynamic> _$KVPutRequestToJson(KVPutRequest instance) =>
    <String, dynamic>{
      'value': instance.value,
      'value_type': _$KVValueTypeEnumMap[instance.valueType]!,
      'ttl_seconds': ?instance.ttlSeconds,
      'expected_version': ?instance.expectedVersion,
      'pinned': ?instance.pinned,
      'tags': ?instance.tags,
    };

const _$KVValueTypeEnumMap = {
  KVValueType.string: 'string',
  KVValueType.number: 'number',
  KVValueType.boolean: 'boolean',
  KVValueType.json: 'json',
  KVValueType.datetime: 'datetime',
  KVValueType.list: 'list',
};
