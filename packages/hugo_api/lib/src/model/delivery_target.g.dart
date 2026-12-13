// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'delivery_target.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeliveryTargetCWProxy {
  DeliveryTarget kind(DeliveryTargetKindEnum kind);

  DeliveryTarget id(String? id);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeliveryTarget(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeliveryTarget(...).copyWith(id: 12, name: "My name")
  /// ````
  DeliveryTarget call({DeliveryTargetKindEnum kind, String? id});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeliveryTarget.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeliveryTarget.copyWith.fieldName(...)`
class _$DeliveryTargetCWProxyImpl implements _$DeliveryTargetCWProxy {
  const _$DeliveryTargetCWProxyImpl(this._value);

  final DeliveryTarget _value;

  @override
  DeliveryTarget kind(DeliveryTargetKindEnum kind) => this(kind: kind);

  @override
  DeliveryTarget id(String? id) => this(id: id);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeliveryTarget(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeliveryTarget(...).copyWith(id: 12, name: "My name")
  /// ````
  DeliveryTarget call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? id = const $CopyWithPlaceholder(),
  }) {
    return DeliveryTarget(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as DeliveryTargetKindEnum,
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
    );
  }
}

extension $DeliveryTargetCopyWith on DeliveryTarget {
  /// Returns a callable class that can be used as follows: `instanceOfDeliveryTarget.copyWith(...)` or like so:`instanceOfDeliveryTarget.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeliveryTargetCWProxy get copyWith => _$DeliveryTargetCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeliveryTarget _$DeliveryTargetFromJson(Map<String, dynamic> json) =>
    $checkedCreate('DeliveryTarget', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['kind']);
      final val = DeliveryTarget(
        kind: $checkedConvert(
          'kind',
          (v) => $enumDecode(_$DeliveryTargetKindEnumEnumMap, v),
        ),
        id: $checkedConvert('id', (v) => v as String?),
      );
      return val;
    });

Map<String, dynamic> _$DeliveryTargetToJson(DeliveryTarget instance) =>
    <String, dynamic>{
      'kind': _$DeliveryTargetKindEnumEnumMap[instance.kind]!,
      'id': ?instance.id,
    };

const _$DeliveryTargetKindEnumEnumMap = {
  DeliveryTargetKindEnum.conversation: 'conversation',
  DeliveryTargetKindEnum.channel: 'channel',
  DeliveryTargetKindEnum.board: 'board',
  DeliveryTargetKindEnum.brief: 'brief',
  DeliveryTargetKindEnum.email: 'email',
};
