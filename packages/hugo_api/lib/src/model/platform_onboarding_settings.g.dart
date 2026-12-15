// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_onboarding_settings.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOnboardingSettingsCWProxy {
  PlatformOnboardingSettings defaultSignupPlanId(String defaultSignupPlanId);

  PlatformOnboardingSettings defaultSignupPlanName(
    String? defaultSignupPlanName,
  );

  PlatformOnboardingSettings defaultJitPlanId(String defaultJitPlanId);

  PlatformOnboardingSettings defaultJitPlanName(String? defaultJitPlanName);

  PlatformOnboardingSettings updatedBy(String updatedBy);

  PlatformOnboardingSettings updatedAt(DateTime updatedAt);

  PlatformOnboardingSettings version(int version);

  PlatformOnboardingSettings auditId(String? auditId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOnboardingSettings(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOnboardingSettings(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOnboardingSettings call({
    String defaultSignupPlanId,
    String? defaultSignupPlanName,
    String defaultJitPlanId,
    String? defaultJitPlanName,
    String updatedBy,
    DateTime updatedAt,
    int version,
    String? auditId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOnboardingSettings.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOnboardingSettings.copyWith.fieldName(...)`
class _$PlatformOnboardingSettingsCWProxyImpl
    implements _$PlatformOnboardingSettingsCWProxy {
  const _$PlatformOnboardingSettingsCWProxyImpl(this._value);

  final PlatformOnboardingSettings _value;

  @override
  PlatformOnboardingSettings defaultSignupPlanId(String defaultSignupPlanId) =>
      this(defaultSignupPlanId: defaultSignupPlanId);

  @override
  PlatformOnboardingSettings defaultSignupPlanName(
    String? defaultSignupPlanName,
  ) => this(defaultSignupPlanName: defaultSignupPlanName);

  @override
  PlatformOnboardingSettings defaultJitPlanId(String defaultJitPlanId) =>
      this(defaultJitPlanId: defaultJitPlanId);

  @override
  PlatformOnboardingSettings defaultJitPlanName(String? defaultJitPlanName) =>
      this(defaultJitPlanName: defaultJitPlanName);

  @override
  PlatformOnboardingSettings updatedBy(String updatedBy) =>
      this(updatedBy: updatedBy);

  @override
  PlatformOnboardingSettings updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  PlatformOnboardingSettings version(int version) => this(version: version);

  @override
  PlatformOnboardingSettings auditId(String? auditId) => this(auditId: auditId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOnboardingSettings(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOnboardingSettings(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOnboardingSettings call({
    Object? defaultSignupPlanId = const $CopyWithPlaceholder(),
    Object? defaultSignupPlanName = const $CopyWithPlaceholder(),
    Object? defaultJitPlanId = const $CopyWithPlaceholder(),
    Object? defaultJitPlanName = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? auditId = const $CopyWithPlaceholder(),
  }) {
    return PlatformOnboardingSettings(
      defaultSignupPlanId: defaultSignupPlanId == const $CopyWithPlaceholder()
          ? _value.defaultSignupPlanId
          // ignore: cast_nullable_to_non_nullable
          : defaultSignupPlanId as String,
      defaultSignupPlanName:
          defaultSignupPlanName == const $CopyWithPlaceholder()
          ? _value.defaultSignupPlanName
          // ignore: cast_nullable_to_non_nullable
          : defaultSignupPlanName as String?,
      defaultJitPlanId: defaultJitPlanId == const $CopyWithPlaceholder()
          ? _value.defaultJitPlanId
          // ignore: cast_nullable_to_non_nullable
          : defaultJitPlanId as String,
      defaultJitPlanName: defaultJitPlanName == const $CopyWithPlaceholder()
          ? _value.defaultJitPlanName
          // ignore: cast_nullable_to_non_nullable
          : defaultJitPlanName as String?,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      auditId: auditId == const $CopyWithPlaceholder()
          ? _value.auditId
          // ignore: cast_nullable_to_non_nullable
          : auditId as String?,
    );
  }
}

extension $PlatformOnboardingSettingsCopyWith on PlatformOnboardingSettings {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOnboardingSettings.copyWith(...)` or like so:`instanceOfPlatformOnboardingSettings.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOnboardingSettingsCWProxy get copyWith =>
      _$PlatformOnboardingSettingsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOnboardingSettings _$PlatformOnboardingSettingsFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformOnboardingSettings',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'default_signup_plan_id',
        'default_jit_plan_id',
        'updated_by',
        'updated_at',
        'version',
      ],
    );
    final val = PlatformOnboardingSettings(
      defaultSignupPlanId: $checkedConvert(
        'default_signup_plan_id',
        (v) => v as String,
      ),
      defaultSignupPlanName: $checkedConvert(
        'default_signup_plan_name',
        (v) => v as String?,
      ),
      defaultJitPlanId: $checkedConvert(
        'default_jit_plan_id',
        (v) => v as String,
      ),
      defaultJitPlanName: $checkedConvert(
        'default_jit_plan_name',
        (v) => v as String?,
      ),
      updatedBy: $checkedConvert('updated_by', (v) => v as String),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => DateTime.parse(v as String),
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      auditId: $checkedConvert('audit_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'defaultSignupPlanId': 'default_signup_plan_id',
    'defaultSignupPlanName': 'default_signup_plan_name',
    'defaultJitPlanId': 'default_jit_plan_id',
    'defaultJitPlanName': 'default_jit_plan_name',
    'updatedBy': 'updated_by',
    'updatedAt': 'updated_at',
    'auditId': 'audit_id',
  },
);

Map<String, dynamic> _$PlatformOnboardingSettingsToJson(
  PlatformOnboardingSettings instance,
) => <String, dynamic>{
  'default_signup_plan_id': instance.defaultSignupPlanId,
  'default_signup_plan_name': ?instance.defaultSignupPlanName,
  'default_jit_plan_id': instance.defaultJitPlanId,
  'default_jit_plan_name': ?instance.defaultJitPlanName,
  'updated_by': instance.updatedBy,
  'updated_at': instance.updatedAt.toIso8601String(),
  'version': instance.version,
  'audit_id': ?instance.auditId,
};
