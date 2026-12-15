// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_onboarding_settings_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOnboardingSettingsUpdateRequestCWProxy {
  PlatformOnboardingSettingsUpdateRequest defaultSignupPlanId(
    String defaultSignupPlanId,
  );

  PlatformOnboardingSettingsUpdateRequest defaultJitPlanId(
    String defaultJitPlanId,
  );

  PlatformOnboardingSettingsUpdateRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOnboardingSettingsUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOnboardingSettingsUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOnboardingSettingsUpdateRequest call({
    String defaultSignupPlanId,
    String defaultJitPlanId,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOnboardingSettingsUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOnboardingSettingsUpdateRequest.copyWith.fieldName(...)`
class _$PlatformOnboardingSettingsUpdateRequestCWProxyImpl
    implements _$PlatformOnboardingSettingsUpdateRequestCWProxy {
  const _$PlatformOnboardingSettingsUpdateRequestCWProxyImpl(this._value);

  final PlatformOnboardingSettingsUpdateRequest _value;

  @override
  PlatformOnboardingSettingsUpdateRequest defaultSignupPlanId(
    String defaultSignupPlanId,
  ) => this(defaultSignupPlanId: defaultSignupPlanId);

  @override
  PlatformOnboardingSettingsUpdateRequest defaultJitPlanId(
    String defaultJitPlanId,
  ) => this(defaultJitPlanId: defaultJitPlanId);

  @override
  PlatformOnboardingSettingsUpdateRequest reason(String? reason) =>
      this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOnboardingSettingsUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOnboardingSettingsUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOnboardingSettingsUpdateRequest call({
    Object? defaultSignupPlanId = const $CopyWithPlaceholder(),
    Object? defaultJitPlanId = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return PlatformOnboardingSettingsUpdateRequest(
      defaultSignupPlanId: defaultSignupPlanId == const $CopyWithPlaceholder()
          ? _value.defaultSignupPlanId
          // ignore: cast_nullable_to_non_nullable
          : defaultSignupPlanId as String,
      defaultJitPlanId: defaultJitPlanId == const $CopyWithPlaceholder()
          ? _value.defaultJitPlanId
          // ignore: cast_nullable_to_non_nullable
          : defaultJitPlanId as String,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $PlatformOnboardingSettingsUpdateRequestCopyWith
    on PlatformOnboardingSettingsUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOnboardingSettingsUpdateRequest.copyWith(...)` or like so:`instanceOfPlatformOnboardingSettingsUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOnboardingSettingsUpdateRequestCWProxy get copyWith =>
      _$PlatformOnboardingSettingsUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOnboardingSettingsUpdateRequest
_$PlatformOnboardingSettingsUpdateRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformOnboardingSettingsUpdateRequest',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['default_signup_plan_id', 'default_jit_plan_id'],
        );
        final val = PlatformOnboardingSettingsUpdateRequest(
          defaultSignupPlanId: $checkedConvert(
            'default_signup_plan_id',
            (v) => v as String,
          ),
          defaultJitPlanId: $checkedConvert(
            'default_jit_plan_id',
            (v) => v as String,
          ),
          reason: $checkedConvert('reason', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'defaultSignupPlanId': 'default_signup_plan_id',
        'defaultJitPlanId': 'default_jit_plan_id',
      },
    );

Map<String, dynamic> _$PlatformOnboardingSettingsUpdateRequestToJson(
  PlatformOnboardingSettingsUpdateRequest instance,
) => <String, dynamic>{
  'default_signup_plan_id': instance.defaultSignupPlanId,
  'default_jit_plan_id': instance.defaultJitPlanId,
  'reason': ?instance.reason,
};
