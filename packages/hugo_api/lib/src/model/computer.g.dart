// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerCWProxy {
  Computer id(String? id);

  Computer name(String? name);

  Computer provider(String? provider);

  Computer providerRef(String? providerRef);

  Computer size(String? size);

  Computer region(String? region);

  Computer state(String? state);

  Computer role(String? role);

  Computer alwaysOn(bool? alwaysOn);

  Computer deviceId(String? deviceId);

  Computer lastActiveAt(DateTime? lastActiveAt);

  Computer createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Computer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Computer(...).copyWith(id: 12, name: "My name")
  /// ````
  Computer call({
    String? id,
    String? name,
    String? provider,
    String? providerRef,
    String? size,
    String? region,
    String? state,
    String? role,
    bool? alwaysOn,
    String? deviceId,
    DateTime? lastActiveAt,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputer.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputer.copyWith.fieldName(...)`
class _$ComputerCWProxyImpl implements _$ComputerCWProxy {
  const _$ComputerCWProxyImpl(this._value);

  final Computer _value;

  @override
  Computer id(String? id) => this(id: id);

  @override
  Computer name(String? name) => this(name: name);

  @override
  Computer provider(String? provider) => this(provider: provider);

  @override
  Computer providerRef(String? providerRef) => this(providerRef: providerRef);

  @override
  Computer size(String? size) => this(size: size);

  @override
  Computer region(String? region) => this(region: region);

  @override
  Computer state(String? state) => this(state: state);

  @override
  Computer role(String? role) => this(role: role);

  @override
  Computer alwaysOn(bool? alwaysOn) => this(alwaysOn: alwaysOn);

  @override
  Computer deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  Computer lastActiveAt(DateTime? lastActiveAt) =>
      this(lastActiveAt: lastActiveAt);

  @override
  Computer createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Computer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Computer(...).copyWith(id: 12, name: "My name")
  /// ````
  Computer call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? providerRef = const $CopyWithPlaceholder(),
    Object? size = const $CopyWithPlaceholder(),
    Object? region = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
    Object? alwaysOn = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? lastActiveAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Computer(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as String?,
      providerRef: providerRef == const $CopyWithPlaceholder()
          ? _value.providerRef
          // ignore: cast_nullable_to_non_nullable
          : providerRef as String?,
      size: size == const $CopyWithPlaceholder()
          ? _value.size
          // ignore: cast_nullable_to_non_nullable
          : size as String?,
      region: region == const $CopyWithPlaceholder()
          ? _value.region
          // ignore: cast_nullable_to_non_nullable
          : region as String?,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as String?,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as String?,
      alwaysOn: alwaysOn == const $CopyWithPlaceholder()
          ? _value.alwaysOn
          // ignore: cast_nullable_to_non_nullable
          : alwaysOn as bool?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      lastActiveAt: lastActiveAt == const $CopyWithPlaceholder()
          ? _value.lastActiveAt
          // ignore: cast_nullable_to_non_nullable
          : lastActiveAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $ComputerCopyWith on Computer {
  /// Returns a callable class that can be used as follows: `instanceOfComputer.copyWith(...)` or like so:`instanceOfComputer.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerCWProxy get copyWith => _$ComputerCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Computer _$ComputerFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Computer',
  json,
  ($checkedConvert) {
    final val = Computer(
      id: $checkedConvert('id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      provider: $checkedConvert('provider', (v) => v as String?),
      providerRef: $checkedConvert('provider_ref', (v) => v as String?),
      size: $checkedConvert('size', (v) => v as String?),
      region: $checkedConvert('region', (v) => v as String?),
      state: $checkedConvert('state', (v) => v as String?),
      role: $checkedConvert('role', (v) => v as String?),
      alwaysOn: $checkedConvert('always_on', (v) => v as bool?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      lastActiveAt: $checkedConvert(
        'last_active_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'providerRef': 'provider_ref',
    'alwaysOn': 'always_on',
    'deviceId': 'device_id',
    'lastActiveAt': 'last_active_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$ComputerToJson(Computer instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'provider': ?instance.provider,
  'provider_ref': ?instance.providerRef,
  'size': ?instance.size,
  'region': ?instance.region,
  'state': ?instance.state,
  'role': ?instance.role,
  'always_on': ?instance.alwaysOn,
  'device_id': ?instance.deviceId,
  'last_active_at': ?instance.lastActiveAt?.toIso8601String(),
  'created_at': ?instance.createdAt?.toIso8601String(),
};
