// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer_control.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerControlCWProxy {
  ComputerControl computerId(String? computerId);

  ComputerControl outcome(String? outcome);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerControl(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerControl(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerControl call({String? computerId, String? outcome});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputerControl.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputerControl.copyWith.fieldName(...)`
class _$ComputerControlCWProxyImpl implements _$ComputerControlCWProxy {
  const _$ComputerControlCWProxyImpl(this._value);

  final ComputerControl _value;

  @override
  ComputerControl computerId(String? computerId) =>
      this(computerId: computerId);

  @override
  ComputerControl outcome(String? outcome) => this(outcome: outcome);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerControl(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerControl(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerControl call({
    Object? computerId = const $CopyWithPlaceholder(),
    Object? outcome = const $CopyWithPlaceholder(),
  }) {
    return ComputerControl(
      computerId: computerId == const $CopyWithPlaceholder()
          ? _value.computerId
          // ignore: cast_nullable_to_non_nullable
          : computerId as String?,
      outcome: outcome == const $CopyWithPlaceholder()
          ? _value.outcome
          // ignore: cast_nullable_to_non_nullable
          : outcome as String?,
    );
  }
}

extension $ComputerControlCopyWith on ComputerControl {
  /// Returns a callable class that can be used as follows: `instanceOfComputerControl.copyWith(...)` or like so:`instanceOfComputerControl.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerControlCWProxy get copyWith => _$ComputerControlCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ComputerControl _$ComputerControlFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ComputerControl', json, ($checkedConvert) {
      final val = ComputerControl(
        computerId: $checkedConvert('computer_id', (v) => v as String?),
        outcome: $checkedConvert('outcome', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'computerId': 'computer_id'});

Map<String, dynamic> _$ComputerControlToJson(ComputerControl instance) =>
    <String, dynamic>{
      'computer_id': ?instance.computerId,
      'outcome': ?instance.outcome,
    };
