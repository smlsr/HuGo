// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'settings_menu_item_capability.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SettingsMenuItemCapabilityCWProxy {
  SettingsMenuItemCapability visible(bool visible);

  SettingsMenuItemCapability enabled(bool enabled);

  SettingsMenuItemCapability personalAllowed(bool personalAllowed);

  SettingsMenuItemCapability teamSharedCount(int teamSharedCount);

  SettingsMenuItemCapability reason(String reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SettingsMenuItemCapability(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SettingsMenuItemCapability(...).copyWith(id: 12, name: "My name")
  /// ````
  SettingsMenuItemCapability call({
    bool visible,
    bool enabled,
    bool personalAllowed,
    int teamSharedCount,
    String reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSettingsMenuItemCapability.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSettingsMenuItemCapability.copyWith.fieldName(...)`
class _$SettingsMenuItemCapabilityCWProxyImpl
    implements _$SettingsMenuItemCapabilityCWProxy {
  const _$SettingsMenuItemCapabilityCWProxyImpl(this._value);

  final SettingsMenuItemCapability _value;

  @override
  SettingsMenuItemCapability visible(bool visible) => this(visible: visible);

  @override
  SettingsMenuItemCapability enabled(bool enabled) => this(enabled: enabled);

  @override
  SettingsMenuItemCapability personalAllowed(bool personalAllowed) =>
      this(personalAllowed: personalAllowed);

  @override
  SettingsMenuItemCapability teamSharedCount(int teamSharedCount) =>
      this(teamSharedCount: teamSharedCount);

  @override
  SettingsMenuItemCapability reason(String reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SettingsMenuItemCapability(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SettingsMenuItemCapability(...).copyWith(id: 12, name: "My name")
  /// ````
  SettingsMenuItemCapability call({
    Object? visible = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? personalAllowed = const $CopyWithPlaceholder(),
    Object? teamSharedCount = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return SettingsMenuItemCapability(
      visible: visible == const $CopyWithPlaceholder()
          ? _value.visible
          // ignore: cast_nullable_to_non_nullable
          : visible as bool,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      personalAllowed: personalAllowed == const $CopyWithPlaceholder()
          ? _value.personalAllowed
          // ignore: cast_nullable_to_non_nullable
          : personalAllowed as bool,
      teamSharedCount: teamSharedCount == const $CopyWithPlaceholder()
          ? _value.teamSharedCount
          // ignore: cast_nullable_to_non_nullable
          : teamSharedCount as int,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String,
    );
  }
}

extension $SettingsMenuItemCapabilityCopyWith on SettingsMenuItemCapability {
  /// Returns a callable class that can be used as follows: `instanceOfSettingsMenuItemCapability.copyWith(...)` or like so:`instanceOfSettingsMenuItemCapability.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SettingsMenuItemCapabilityCWProxy get copyWith =>
      _$SettingsMenuItemCapabilityCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SettingsMenuItemCapability _$SettingsMenuItemCapabilityFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SettingsMenuItemCapability',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'visible',
        'enabled',
        'personal_allowed',
        'team_shared_count',
        'reason',
      ],
    );
    final val = SettingsMenuItemCapability(
      visible: $checkedConvert('visible', (v) => v as bool),
      enabled: $checkedConvert('enabled', (v) => v as bool),
      personalAllowed: $checkedConvert('personal_allowed', (v) => v as bool),
      teamSharedCount: $checkedConvert(
        'team_shared_count',
        (v) => (v as num).toInt(),
      ),
      reason: $checkedConvert('reason', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'personalAllowed': 'personal_allowed',
    'teamSharedCount': 'team_shared_count',
  },
);

Map<String, dynamic> _$SettingsMenuItemCapabilityToJson(
  SettingsMenuItemCapability instance,
) => <String, dynamic>{
  'visible': instance.visible,
  'enabled': instance.enabled,
  'personal_allowed': instance.personalAllowed,
  'team_shared_count': instance.teamSharedCount,
  'reason': instance.reason,
};
