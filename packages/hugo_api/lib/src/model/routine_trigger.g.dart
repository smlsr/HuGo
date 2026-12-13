// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'routine_trigger.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RoutineTriggerCWProxy {
  RoutineTrigger id(String? id);

  RoutineTrigger routineId(String? routineId);

  RoutineTrigger kind(RoutineTriggerKindEnum? kind);

  RoutineTrigger spec(Map<String, Object?>? spec);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineTrigger(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineTrigger(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineTrigger call({
    String? id,
    String? routineId,
    RoutineTriggerKindEnum? kind,
    Map<String, Object?>? spec,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRoutineTrigger.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRoutineTrigger.copyWith.fieldName(...)`
class _$RoutineTriggerCWProxyImpl implements _$RoutineTriggerCWProxy {
  const _$RoutineTriggerCWProxyImpl(this._value);

  final RoutineTrigger _value;

  @override
  RoutineTrigger id(String? id) => this(id: id);

  @override
  RoutineTrigger routineId(String? routineId) => this(routineId: routineId);

  @override
  RoutineTrigger kind(RoutineTriggerKindEnum? kind) => this(kind: kind);

  @override
  RoutineTrigger spec(Map<String, Object?>? spec) => this(spec: spec);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RoutineTrigger(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RoutineTrigger(...).copyWith(id: 12, name: "My name")
  /// ````
  RoutineTrigger call({
    Object? id = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? spec = const $CopyWithPlaceholder(),
  }) {
    return RoutineTrigger(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as RoutineTriggerKindEnum?,
      spec: spec == const $CopyWithPlaceholder()
          ? _value.spec
          // ignore: cast_nullable_to_non_nullable
          : spec as Map<String, Object?>?,
    );
  }
}

extension $RoutineTriggerCopyWith on RoutineTrigger {
  /// Returns a callable class that can be used as follows: `instanceOfRoutineTrigger.copyWith(...)` or like so:`instanceOfRoutineTrigger.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RoutineTriggerCWProxy get copyWith => _$RoutineTriggerCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RoutineTrigger _$RoutineTriggerFromJson(Map<String, dynamic> json) =>
    $checkedCreate('RoutineTrigger', json, ($checkedConvert) {
      final val = RoutineTrigger(
        id: $checkedConvert('id', (v) => v as String?),
        routineId: $checkedConvert('routine_id', (v) => v as String?),
        kind: $checkedConvert(
          'kind',
          (v) => $enumDecodeNullable(_$RoutineTriggerKindEnumEnumMap, v),
        ),
        spec: $checkedConvert('spec', (v) => v as Map<String, dynamic>?),
      );
      return val;
    }, fieldKeyMap: const {'routineId': 'routine_id'});

Map<String, dynamic> _$RoutineTriggerToJson(RoutineTrigger instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'routine_id': ?instance.routineId,
      'kind': ?_$RoutineTriggerKindEnumEnumMap[instance.kind],
      'spec': ?instance.spec,
    };

const _$RoutineTriggerKindEnumEnumMap = {
  RoutineTriggerKindEnum.schedule: 'schedule',
  RoutineTriggerKindEnum.once: 'once',
  RoutineTriggerKindEnum.webhook: 'webhook',
  RoutineTriggerKindEnum.email: 'email',
  RoutineTriggerKindEnum.appEvent: 'app_event',
  RoutineTriggerKindEnum.watch: 'watch',
  RoutineTriggerKindEnum.page: 'page',
  RoutineTriggerKindEnum.manual: 'manual',
};
