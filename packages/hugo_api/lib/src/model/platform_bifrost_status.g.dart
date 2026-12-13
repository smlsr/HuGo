// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostStatusCWProxy {
  PlatformBifrostStatus service(String? service);

  PlatformBifrostStatus health(String? health);

  PlatformBifrostStatus activeProviderPools(List<String>? activeProviderPools);

  PlatformBifrostStatus googleBackendMode(String? googleBackendMode);

  PlatformBifrostStatus reloadMode(String? reloadMode);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostStatus call({
    String? service,
    String? health,
    List<String>? activeProviderPools,
    String? googleBackendMode,
    String? reloadMode,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostStatus.copyWith.fieldName(...)`
class _$PlatformBifrostStatusCWProxyImpl
    implements _$PlatformBifrostStatusCWProxy {
  const _$PlatformBifrostStatusCWProxyImpl(this._value);

  final PlatformBifrostStatus _value;

  @override
  PlatformBifrostStatus service(String? service) => this(service: service);

  @override
  PlatformBifrostStatus health(String? health) => this(health: health);

  @override
  PlatformBifrostStatus activeProviderPools(
    List<String>? activeProviderPools,
  ) => this(activeProviderPools: activeProviderPools);

  @override
  PlatformBifrostStatus googleBackendMode(String? googleBackendMode) =>
      this(googleBackendMode: googleBackendMode);

  @override
  PlatformBifrostStatus reloadMode(String? reloadMode) =>
      this(reloadMode: reloadMode);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostStatus call({
    Object? service = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? activeProviderPools = const $CopyWithPlaceholder(),
    Object? googleBackendMode = const $CopyWithPlaceholder(),
    Object? reloadMode = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostStatus(
      service: service == const $CopyWithPlaceholder()
          ? _value.service
          // ignore: cast_nullable_to_non_nullable
          : service as String?,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String?,
      activeProviderPools: activeProviderPools == const $CopyWithPlaceholder()
          ? _value.activeProviderPools
          // ignore: cast_nullable_to_non_nullable
          : activeProviderPools as List<String>?,
      googleBackendMode: googleBackendMode == const $CopyWithPlaceholder()
          ? _value.googleBackendMode
          // ignore: cast_nullable_to_non_nullable
          : googleBackendMode as String?,
      reloadMode: reloadMode == const $CopyWithPlaceholder()
          ? _value.reloadMode
          // ignore: cast_nullable_to_non_nullable
          : reloadMode as String?,
    );
  }
}

extension $PlatformBifrostStatusCopyWith on PlatformBifrostStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostStatus.copyWith(...)` or like so:`instanceOfPlatformBifrostStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostStatusCWProxy get copyWith =>
      _$PlatformBifrostStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostStatus _$PlatformBifrostStatusFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostStatus',
  json,
  ($checkedConvert) {
    final val = PlatformBifrostStatus(
      service: $checkedConvert('service', (v) => v as String?),
      health: $checkedConvert('health', (v) => v as String?),
      activeProviderPools: $checkedConvert(
        'active_provider_pools',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      googleBackendMode: $checkedConvert(
        'google_backend_mode',
        (v) => v as String?,
      ),
      reloadMode: $checkedConvert('reload_mode', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'activeProviderPools': 'active_provider_pools',
    'googleBackendMode': 'google_backend_mode',
    'reloadMode': 'reload_mode',
  },
);

Map<String, dynamic> _$PlatformBifrostStatusToJson(
  PlatformBifrostStatus instance,
) => <String, dynamic>{
  'service': ?instance.service,
  'health': ?instance.health,
  'active_provider_pools': ?instance.activeProviderPools,
  'google_backend_mode': ?instance.googleBackendMode,
  'reload_mode': ?instance.reloadMode,
};
