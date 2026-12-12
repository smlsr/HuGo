// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'entitlement_limits.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EntitlementLimitsCWProxy {
  EntitlementLimits maxBots(int maxBots);

  EntitlementLimits maxCompanions(int maxCompanions);

  EntitlementLimits maxAlwaysOn(int maxAlwaysOn);

  EntitlementLimits allowedSizes(
    List<EntitlementLimitsAllowedSizesEnum> allowedSizes,
  );

  EntitlementLimits allowedProviders(
    List<EntitlementLimitsAllowedProvidersEnum> allowedProviders,
  );

  EntitlementLimits computerHoursPerMo(int computerHoursPerMo);

  EntitlementLimits maxRoutinesPerBot(int maxRoutinesPerBot);

  EntitlementLimits inferenceCreditUsd(double inferenceCreditUsd);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementLimits(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementLimits(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementLimits call({
    int maxBots,
    int maxCompanions,
    int maxAlwaysOn,
    List<EntitlementLimitsAllowedSizesEnum> allowedSizes,
    List<EntitlementLimitsAllowedProvidersEnum> allowedProviders,
    int computerHoursPerMo,
    int maxRoutinesPerBot,
    double inferenceCreditUsd,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEntitlementLimits.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEntitlementLimits.copyWith.fieldName(...)`
class _$EntitlementLimitsCWProxyImpl implements _$EntitlementLimitsCWProxy {
  const _$EntitlementLimitsCWProxyImpl(this._value);

  final EntitlementLimits _value;

  @override
  EntitlementLimits maxBots(int maxBots) => this(maxBots: maxBots);

  @override
  EntitlementLimits maxCompanions(int maxCompanions) =>
      this(maxCompanions: maxCompanions);

  @override
  EntitlementLimits maxAlwaysOn(int maxAlwaysOn) =>
      this(maxAlwaysOn: maxAlwaysOn);

  @override
  EntitlementLimits allowedSizes(
    List<EntitlementLimitsAllowedSizesEnum> allowedSizes,
  ) => this(allowedSizes: allowedSizes);

  @override
  EntitlementLimits allowedProviders(
    List<EntitlementLimitsAllowedProvidersEnum> allowedProviders,
  ) => this(allowedProviders: allowedProviders);

  @override
  EntitlementLimits computerHoursPerMo(int computerHoursPerMo) =>
      this(computerHoursPerMo: computerHoursPerMo);

  @override
  EntitlementLimits maxRoutinesPerBot(int maxRoutinesPerBot) =>
      this(maxRoutinesPerBot: maxRoutinesPerBot);

  @override
  EntitlementLimits inferenceCreditUsd(double inferenceCreditUsd) =>
      this(inferenceCreditUsd: inferenceCreditUsd);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementLimits(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementLimits(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementLimits call({
    Object? maxBots = const $CopyWithPlaceholder(),
    Object? maxCompanions = const $CopyWithPlaceholder(),
    Object? maxAlwaysOn = const $CopyWithPlaceholder(),
    Object? allowedSizes = const $CopyWithPlaceholder(),
    Object? allowedProviders = const $CopyWithPlaceholder(),
    Object? computerHoursPerMo = const $CopyWithPlaceholder(),
    Object? maxRoutinesPerBot = const $CopyWithPlaceholder(),
    Object? inferenceCreditUsd = const $CopyWithPlaceholder(),
  }) {
    return EntitlementLimits(
      maxBots: maxBots == const $CopyWithPlaceholder()
          ? _value.maxBots
          // ignore: cast_nullable_to_non_nullable
          : maxBots as int,
      maxCompanions: maxCompanions == const $CopyWithPlaceholder()
          ? _value.maxCompanions
          // ignore: cast_nullable_to_non_nullable
          : maxCompanions as int,
      maxAlwaysOn: maxAlwaysOn == const $CopyWithPlaceholder()
          ? _value.maxAlwaysOn
          // ignore: cast_nullable_to_non_nullable
          : maxAlwaysOn as int,
      allowedSizes: allowedSizes == const $CopyWithPlaceholder()
          ? _value.allowedSizes
          // ignore: cast_nullable_to_non_nullable
          : allowedSizes as List<EntitlementLimitsAllowedSizesEnum>,
      allowedProviders: allowedProviders == const $CopyWithPlaceholder()
          ? _value.allowedProviders
          // ignore: cast_nullable_to_non_nullable
          : allowedProviders as List<EntitlementLimitsAllowedProvidersEnum>,
      computerHoursPerMo: computerHoursPerMo == const $CopyWithPlaceholder()
          ? _value.computerHoursPerMo
          // ignore: cast_nullable_to_non_nullable
          : computerHoursPerMo as int,
      maxRoutinesPerBot: maxRoutinesPerBot == const $CopyWithPlaceholder()
          ? _value.maxRoutinesPerBot
          // ignore: cast_nullable_to_non_nullable
          : maxRoutinesPerBot as int,
      inferenceCreditUsd: inferenceCreditUsd == const $CopyWithPlaceholder()
          ? _value.inferenceCreditUsd
          // ignore: cast_nullable_to_non_nullable
          : inferenceCreditUsd as double,
    );
  }
}

extension $EntitlementLimitsCopyWith on EntitlementLimits {
  /// Returns a callable class that can be used as follows: `instanceOfEntitlementLimits.copyWith(...)` or like so:`instanceOfEntitlementLimits.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EntitlementLimitsCWProxy get copyWith =>
      _$EntitlementLimitsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EntitlementLimits _$EntitlementLimitsFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EntitlementLimits',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'max_bots',
        'max_companions',
        'max_always_on',
        'allowed_sizes',
        'allowed_providers',
        'computer_hours_per_mo',
        'max_routines_per_bot',
        'inference_credit_usd',
      ],
    );
    final val = EntitlementLimits(
      maxBots: $checkedConvert('max_bots', (v) => (v as num).toInt()),
      maxCompanions: $checkedConvert(
        'max_companions',
        (v) => (v as num).toInt(),
      ),
      maxAlwaysOn: $checkedConvert('max_always_on', (v) => (v as num).toInt()),
      allowedSizes: $checkedConvert(
        'allowed_sizes',
        (v) => (v as List<dynamic>)
            .map(
              (e) => $enumDecode(_$EntitlementLimitsAllowedSizesEnumEnumMap, e),
            )
            .toList(),
      ),
      allowedProviders: $checkedConvert(
        'allowed_providers',
        (v) => (v as List<dynamic>)
            .map(
              (e) => $enumDecode(
                _$EntitlementLimitsAllowedProvidersEnumEnumMap,
                e,
              ),
            )
            .toList(),
      ),
      computerHoursPerMo: $checkedConvert(
        'computer_hours_per_mo',
        (v) => (v as num).toInt(),
      ),
      maxRoutinesPerBot: $checkedConvert(
        'max_routines_per_bot',
        (v) => (v as num).toInt(),
      ),
      inferenceCreditUsd: $checkedConvert(
        'inference_credit_usd',
        (v) => (v as num).toDouble(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'maxBots': 'max_bots',
    'maxCompanions': 'max_companions',
    'maxAlwaysOn': 'max_always_on',
    'allowedSizes': 'allowed_sizes',
    'allowedProviders': 'allowed_providers',
    'computerHoursPerMo': 'computer_hours_per_mo',
    'maxRoutinesPerBot': 'max_routines_per_bot',
    'inferenceCreditUsd': 'inference_credit_usd',
  },
);

Map<String, dynamic> _$EntitlementLimitsToJson(EntitlementLimits instance) =>
    <String, dynamic>{
      'max_bots': instance.maxBots,
      'max_companions': instance.maxCompanions,
      'max_always_on': instance.maxAlwaysOn,
      'allowed_sizes': instance.allowedSizes
          .map((e) => _$EntitlementLimitsAllowedSizesEnumEnumMap[e]!)
          .toList(),
      'allowed_providers': instance.allowedProviders
          .map((e) => _$EntitlementLimitsAllowedProvidersEnumEnumMap[e]!)
          .toList(),
      'computer_hours_per_mo': instance.computerHoursPerMo,
      'max_routines_per_bot': instance.maxRoutinesPerBot,
      'inference_credit_usd': instance.inferenceCreditUsd,
    };

const _$EntitlementLimitsAllowedSizesEnumEnumMap = {
  EntitlementLimitsAllowedSizesEnum.small: 'small',
  EntitlementLimitsAllowedSizesEnum.standard: 'standard',
  EntitlementLimitsAllowedSizesEnum.large: 'large',
};

const _$EntitlementLimitsAllowedProvidersEnumEnumMap = {
  EntitlementLimitsAllowedProvidersEnum.docker: 'docker',
  EntitlementLimitsAllowedProvidersEnum.e2b: 'e2b',
  EntitlementLimitsAllowedProvidersEnum.fly: 'fly',
};
