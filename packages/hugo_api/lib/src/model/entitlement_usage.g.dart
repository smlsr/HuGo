// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'entitlement_usage.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EntitlementUsageCWProxy {
  EntitlementUsage bots(int bots);

  EntitlementUsage companions(int companions);

  EntitlementUsage managedCompanions(int managedCompanions);

  EntitlementUsage ownProviderCompanions(int ownProviderCompanions);

  EntitlementUsage localDockerComputers(int localDockerComputers);

  EntitlementUsage alwaysOn(int alwaysOn);

  EntitlementUsage computerHoursUsed(double computerHoursUsed);

  EntitlementUsage routinesMaxPerBot(int routinesMaxPerBot);

  EntitlementUsage inferenceCreditUsedUsd(double inferenceCreditUsedUsd);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementUsage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementUsage(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementUsage call({
    int bots,
    int companions,
    int managedCompanions,
    int ownProviderCompanions,
    int localDockerComputers,
    int alwaysOn,
    double computerHoursUsed,
    int routinesMaxPerBot,
    double inferenceCreditUsedUsd,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEntitlementUsage.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEntitlementUsage.copyWith.fieldName(...)`
class _$EntitlementUsageCWProxyImpl implements _$EntitlementUsageCWProxy {
  const _$EntitlementUsageCWProxyImpl(this._value);

  final EntitlementUsage _value;

  @override
  EntitlementUsage bots(int bots) => this(bots: bots);

  @override
  EntitlementUsage companions(int companions) => this(companions: companions);

  @override
  EntitlementUsage managedCompanions(int managedCompanions) =>
      this(managedCompanions: managedCompanions);

  @override
  EntitlementUsage ownProviderCompanions(int ownProviderCompanions) =>
      this(ownProviderCompanions: ownProviderCompanions);

  @override
  EntitlementUsage localDockerComputers(int localDockerComputers) =>
      this(localDockerComputers: localDockerComputers);

  @override
  EntitlementUsage alwaysOn(int alwaysOn) => this(alwaysOn: alwaysOn);

  @override
  EntitlementUsage computerHoursUsed(double computerHoursUsed) =>
      this(computerHoursUsed: computerHoursUsed);

  @override
  EntitlementUsage routinesMaxPerBot(int routinesMaxPerBot) =>
      this(routinesMaxPerBot: routinesMaxPerBot);

  @override
  EntitlementUsage inferenceCreditUsedUsd(double inferenceCreditUsedUsd) =>
      this(inferenceCreditUsedUsd: inferenceCreditUsedUsd);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementUsage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementUsage(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementUsage call({
    Object? bots = const $CopyWithPlaceholder(),
    Object? companions = const $CopyWithPlaceholder(),
    Object? managedCompanions = const $CopyWithPlaceholder(),
    Object? ownProviderCompanions = const $CopyWithPlaceholder(),
    Object? localDockerComputers = const $CopyWithPlaceholder(),
    Object? alwaysOn = const $CopyWithPlaceholder(),
    Object? computerHoursUsed = const $CopyWithPlaceholder(),
    Object? routinesMaxPerBot = const $CopyWithPlaceholder(),
    Object? inferenceCreditUsedUsd = const $CopyWithPlaceholder(),
  }) {
    return EntitlementUsage(
      bots: bots == const $CopyWithPlaceholder()
          ? _value.bots
          // ignore: cast_nullable_to_non_nullable
          : bots as int,
      companions: companions == const $CopyWithPlaceholder()
          ? _value.companions
          // ignore: cast_nullable_to_non_nullable
          : companions as int,
      managedCompanions: managedCompanions == const $CopyWithPlaceholder()
          ? _value.managedCompanions
          // ignore: cast_nullable_to_non_nullable
          : managedCompanions as int,
      ownProviderCompanions:
          ownProviderCompanions == const $CopyWithPlaceholder()
          ? _value.ownProviderCompanions
          // ignore: cast_nullable_to_non_nullable
          : ownProviderCompanions as int,
      localDockerComputers: localDockerComputers == const $CopyWithPlaceholder()
          ? _value.localDockerComputers
          // ignore: cast_nullable_to_non_nullable
          : localDockerComputers as int,
      alwaysOn: alwaysOn == const $CopyWithPlaceholder()
          ? _value.alwaysOn
          // ignore: cast_nullable_to_non_nullable
          : alwaysOn as int,
      computerHoursUsed: computerHoursUsed == const $CopyWithPlaceholder()
          ? _value.computerHoursUsed
          // ignore: cast_nullable_to_non_nullable
          : computerHoursUsed as double,
      routinesMaxPerBot: routinesMaxPerBot == const $CopyWithPlaceholder()
          ? _value.routinesMaxPerBot
          // ignore: cast_nullable_to_non_nullable
          : routinesMaxPerBot as int,
      inferenceCreditUsedUsd:
          inferenceCreditUsedUsd == const $CopyWithPlaceholder()
          ? _value.inferenceCreditUsedUsd
          // ignore: cast_nullable_to_non_nullable
          : inferenceCreditUsedUsd as double,
    );
  }
}

extension $EntitlementUsageCopyWith on EntitlementUsage {
  /// Returns a callable class that can be used as follows: `instanceOfEntitlementUsage.copyWith(...)` or like so:`instanceOfEntitlementUsage.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EntitlementUsageCWProxy get copyWith => _$EntitlementUsageCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EntitlementUsage _$EntitlementUsageFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'EntitlementUsage',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'bots',
            'companions',
            'managed_companions',
            'own_provider_companions',
            'local_docker_computers',
            'always_on',
            'computer_hours_used',
            'routines_max_per_bot',
            'inference_credit_used_usd',
          ],
        );
        final val = EntitlementUsage(
          bots: $checkedConvert('bots', (v) => (v as num).toInt()),
          companions: $checkedConvert('companions', (v) => (v as num).toInt()),
          managedCompanions: $checkedConvert(
            'managed_companions',
            (v) => (v as num).toInt(),
          ),
          ownProviderCompanions: $checkedConvert(
            'own_provider_companions',
            (v) => (v as num).toInt(),
          ),
          localDockerComputers: $checkedConvert(
            'local_docker_computers',
            (v) => (v as num).toInt(),
          ),
          alwaysOn: $checkedConvert('always_on', (v) => (v as num).toInt()),
          computerHoursUsed: $checkedConvert(
            'computer_hours_used',
            (v) => (v as num).toDouble(),
          ),
          routinesMaxPerBot: $checkedConvert(
            'routines_max_per_bot',
            (v) => (v as num).toInt(),
          ),
          inferenceCreditUsedUsd: $checkedConvert(
            'inference_credit_used_usd',
            (v) => (v as num).toDouble(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'managedCompanions': 'managed_companions',
        'ownProviderCompanions': 'own_provider_companions',
        'localDockerComputers': 'local_docker_computers',
        'alwaysOn': 'always_on',
        'computerHoursUsed': 'computer_hours_used',
        'routinesMaxPerBot': 'routines_max_per_bot',
        'inferenceCreditUsedUsd': 'inference_credit_used_usd',
      },
    );

Map<String, dynamic> _$EntitlementUsageToJson(EntitlementUsage instance) =>
    <String, dynamic>{
      'bots': instance.bots,
      'companions': instance.companions,
      'managed_companions': instance.managedCompanions,
      'own_provider_companions': instance.ownProviderCompanions,
      'local_docker_computers': instance.localDockerComputers,
      'always_on': instance.alwaysOn,
      'computer_hours_used': instance.computerHoursUsed,
      'routines_max_per_bot': instance.routinesMaxPerBot,
      'inference_credit_used_usd': instance.inferenceCreditUsedUsd,
    };
