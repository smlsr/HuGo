// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_secret_external_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformSecretExternalStatusCWProxy {
  PlatformSecretExternalStatus key(String key);

  PlatformSecretExternalStatus configured(bool configured);

  PlatformSecretExternalStatus source_(
    PlatformSecretExternalStatusSource_Enum source_,
  );

  PlatformSecretExternalStatus secretRef(String? secretRef);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformSecretExternalStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformSecretExternalStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformSecretExternalStatus call({
    String key,
    bool configured,
    PlatformSecretExternalStatusSource_Enum source_,
    String? secretRef,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformSecretExternalStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformSecretExternalStatus.copyWith.fieldName(...)`
class _$PlatformSecretExternalStatusCWProxyImpl
    implements _$PlatformSecretExternalStatusCWProxy {
  const _$PlatformSecretExternalStatusCWProxyImpl(this._value);

  final PlatformSecretExternalStatus _value;

  @override
  PlatformSecretExternalStatus key(String key) => this(key: key);

  @override
  PlatformSecretExternalStatus configured(bool configured) =>
      this(configured: configured);

  @override
  PlatformSecretExternalStatus source_(
    PlatformSecretExternalStatusSource_Enum source_,
  ) => this(source_: source_);

  @override
  PlatformSecretExternalStatus secretRef(String? secretRef) =>
      this(secretRef: secretRef);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformSecretExternalStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformSecretExternalStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformSecretExternalStatus call({
    Object? key = const $CopyWithPlaceholder(),
    Object? configured = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
  }) {
    return PlatformSecretExternalStatus(
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      configured: configured == const $CopyWithPlaceholder()
          ? _value.configured
          // ignore: cast_nullable_to_non_nullable
          : configured as bool,
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as PlatformSecretExternalStatusSource_Enum,
      secretRef: secretRef == const $CopyWithPlaceholder()
          ? _value.secretRef
          // ignore: cast_nullable_to_non_nullable
          : secretRef as String?,
    );
  }
}

extension $PlatformSecretExternalStatusCopyWith
    on PlatformSecretExternalStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformSecretExternalStatus.copyWith(...)` or like so:`instanceOfPlatformSecretExternalStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformSecretExternalStatusCWProxy get copyWith =>
      _$PlatformSecretExternalStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformSecretExternalStatus _$PlatformSecretExternalStatusFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformSecretExternalStatus',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['key', 'configured', 'source']);
    final val = PlatformSecretExternalStatus(
      key: $checkedConvert('key', (v) => v as String),
      configured: $checkedConvert('configured', (v) => v as bool),
      source_: $checkedConvert(
        'source',
        (v) => $enumDecode(_$PlatformSecretExternalStatusSource_EnumEnumMap, v),
      ),
      secretRef: $checkedConvert('secret_ref', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'source_': 'source', 'secretRef': 'secret_ref'},
);

Map<String, dynamic> _$PlatformSecretExternalStatusToJson(
  PlatformSecretExternalStatus instance,
) => <String, dynamic>{
  'key': instance.key,
  'configured': instance.configured,
  'source': _$PlatformSecretExternalStatusSource_EnumEnumMap[instance.source_]!,
  'secret_ref': ?instance.secretRef,
};

const _$PlatformSecretExternalStatusSource_EnumEnumMap = {
  PlatformSecretExternalStatusSource_Enum.gsm: 'gsm',
  PlatformSecretExternalStatusSource_Enum.env: 'env',
  PlatformSecretExternalStatusSource_Enum.none: 'none',
};
