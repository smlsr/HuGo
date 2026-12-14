// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_team_inference_config_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutTeamInferenceConfigRequestCWProxy {
  PutTeamInferenceConfigRequest teamTokenEnabled(bool teamTokenEnabled);

  PutTeamInferenceConfigRequest teamByokEnabled(bool teamByokEnabled);

  PutTeamInferenceConfigRequest cloudInferenceEnabled(
    bool? cloudInferenceEnabled,
  );

  PutTeamInferenceConfigRequest allowPersonalByok(bool? allowPersonalByok);

  PutTeamInferenceConfigRequest monthlyBudgetMicros(int monthlyBudgetMicros);

  PutTeamInferenceConfigRequest enabledModels(List<String> enabledModels);

  PutTeamInferenceConfigRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutTeamInferenceConfigRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutTeamInferenceConfigRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutTeamInferenceConfigRequest call({
    bool teamTokenEnabled,
    bool teamByokEnabled,
    bool? cloudInferenceEnabled,
    bool? allowPersonalByok,
    int monthlyBudgetMicros,
    List<String> enabledModels,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutTeamInferenceConfigRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutTeamInferenceConfigRequest.copyWith.fieldName(...)`
class _$PutTeamInferenceConfigRequestCWProxyImpl
    implements _$PutTeamInferenceConfigRequestCWProxy {
  const _$PutTeamInferenceConfigRequestCWProxyImpl(this._value);

  final PutTeamInferenceConfigRequest _value;

  @override
  PutTeamInferenceConfigRequest teamTokenEnabled(bool teamTokenEnabled) =>
      this(teamTokenEnabled: teamTokenEnabled);

  @override
  PutTeamInferenceConfigRequest teamByokEnabled(bool teamByokEnabled) =>
      this(teamByokEnabled: teamByokEnabled);

  @override
  PutTeamInferenceConfigRequest cloudInferenceEnabled(
    bool? cloudInferenceEnabled,
  ) => this(cloudInferenceEnabled: cloudInferenceEnabled);

  @override
  PutTeamInferenceConfigRequest allowPersonalByok(bool? allowPersonalByok) =>
      this(allowPersonalByok: allowPersonalByok);

  @override
  PutTeamInferenceConfigRequest monthlyBudgetMicros(int monthlyBudgetMicros) =>
      this(monthlyBudgetMicros: monthlyBudgetMicros);

  @override
  PutTeamInferenceConfigRequest enabledModels(List<String> enabledModels) =>
      this(enabledModels: enabledModels);

  @override
  PutTeamInferenceConfigRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutTeamInferenceConfigRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutTeamInferenceConfigRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutTeamInferenceConfigRequest call({
    Object? teamTokenEnabled = const $CopyWithPlaceholder(),
    Object? teamByokEnabled = const $CopyWithPlaceholder(),
    Object? cloudInferenceEnabled = const $CopyWithPlaceholder(),
    Object? allowPersonalByok = const $CopyWithPlaceholder(),
    Object? monthlyBudgetMicros = const $CopyWithPlaceholder(),
    Object? enabledModels = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return PutTeamInferenceConfigRequest(
      teamTokenEnabled: teamTokenEnabled == const $CopyWithPlaceholder()
          ? _value.teamTokenEnabled
          // ignore: cast_nullable_to_non_nullable
          : teamTokenEnabled as bool,
      teamByokEnabled: teamByokEnabled == const $CopyWithPlaceholder()
          ? _value.teamByokEnabled
          // ignore: cast_nullable_to_non_nullable
          : teamByokEnabled as bool,
      cloudInferenceEnabled:
          cloudInferenceEnabled == const $CopyWithPlaceholder()
          ? _value.cloudInferenceEnabled
          // ignore: cast_nullable_to_non_nullable
          : cloudInferenceEnabled as bool?,
      allowPersonalByok: allowPersonalByok == const $CopyWithPlaceholder()
          ? _value.allowPersonalByok
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalByok as bool?,
      monthlyBudgetMicros: monthlyBudgetMicros == const $CopyWithPlaceholder()
          ? _value.monthlyBudgetMicros
          // ignore: cast_nullable_to_non_nullable
          : monthlyBudgetMicros as int,
      enabledModels: enabledModels == const $CopyWithPlaceholder()
          ? _value.enabledModels
          // ignore: cast_nullable_to_non_nullable
          : enabledModels as List<String>,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $PutTeamInferenceConfigRequestCopyWith
    on PutTeamInferenceConfigRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutTeamInferenceConfigRequest.copyWith(...)` or like so:`instanceOfPutTeamInferenceConfigRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutTeamInferenceConfigRequestCWProxy get copyWith =>
      _$PutTeamInferenceConfigRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutTeamInferenceConfigRequest _$PutTeamInferenceConfigRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutTeamInferenceConfigRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'team_token_enabled',
        'team_byok_enabled',
        'monthly_budget_micros',
        'enabled_models',
      ],
    );
    final val = PutTeamInferenceConfigRequest(
      teamTokenEnabled: $checkedConvert('team_token_enabled', (v) => v as bool),
      teamByokEnabled: $checkedConvert('team_byok_enabled', (v) => v as bool),
      cloudInferenceEnabled: $checkedConvert(
        'cloud_inference_enabled',
        (v) => v as bool?,
      ),
      allowPersonalByok: $checkedConvert(
        'allow_personal_byok',
        (v) => v as bool?,
      ),
      monthlyBudgetMicros: $checkedConvert(
        'monthly_budget_micros',
        (v) => (v as num).toInt(),
      ),
      enabledModels: $checkedConvert(
        'enabled_models',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'teamTokenEnabled': 'team_token_enabled',
    'teamByokEnabled': 'team_byok_enabled',
    'cloudInferenceEnabled': 'cloud_inference_enabled',
    'allowPersonalByok': 'allow_personal_byok',
    'monthlyBudgetMicros': 'monthly_budget_micros',
    'enabledModels': 'enabled_models',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$PutTeamInferenceConfigRequestToJson(
  PutTeamInferenceConfigRequest instance,
) => <String, dynamic>{
  'team_token_enabled': instance.teamTokenEnabled,
  'team_byok_enabled': instance.teamByokEnabled,
  'cloud_inference_enabled': ?instance.cloudInferenceEnabled,
  'allow_personal_byok': ?instance.allowPersonalByok,
  'monthly_budget_micros': instance.monthlyBudgetMicros,
  'enabled_models': instance.enabledModels,
  'expected_version': ?instance.expectedVersion,
};
