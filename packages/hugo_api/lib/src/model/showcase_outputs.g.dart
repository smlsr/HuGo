// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_outputs.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseOutputsCWProxy {
  ShowcaseOutputs deliver(String deliver);

  ShowcaseOutputs formats(List<String>? formats);

  ShowcaseOutputs description(String description);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseOutputs(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseOutputs(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseOutputs call({
    String deliver,
    List<String>? formats,
    String description,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseOutputs.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseOutputs.copyWith.fieldName(...)`
class _$ShowcaseOutputsCWProxyImpl implements _$ShowcaseOutputsCWProxy {
  const _$ShowcaseOutputsCWProxyImpl(this._value);

  final ShowcaseOutputs _value;

  @override
  ShowcaseOutputs deliver(String deliver) => this(deliver: deliver);

  @override
  ShowcaseOutputs formats(List<String>? formats) => this(formats: formats);

  @override
  ShowcaseOutputs description(String description) =>
      this(description: description);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseOutputs(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseOutputs(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseOutputs call({
    Object? deliver = const $CopyWithPlaceholder(),
    Object? formats = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseOutputs(
      deliver: deliver == const $CopyWithPlaceholder()
          ? _value.deliver
          // ignore: cast_nullable_to_non_nullable
          : deliver as String,
      formats: formats == const $CopyWithPlaceholder()
          ? _value.formats
          // ignore: cast_nullable_to_non_nullable
          : formats as List<String>?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String,
    );
  }
}

extension $ShowcaseOutputsCopyWith on ShowcaseOutputs {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseOutputs.copyWith(...)` or like so:`instanceOfShowcaseOutputs.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseOutputsCWProxy get copyWith => _$ShowcaseOutputsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseOutputs _$ShowcaseOutputsFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcaseOutputs', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['deliver', 'description']);
      final val = ShowcaseOutputs(
        deliver: $checkedConvert('deliver', (v) => v as String),
        formats: $checkedConvert(
          'formats',
          (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
        ),
        description: $checkedConvert('description', (v) => v as String),
      );
      return val;
    });

Map<String, dynamic> _$ShowcaseOutputsToJson(ShowcaseOutputs instance) =>
    <String, dynamic>{
      'deliver': instance.deliver,
      'formats': ?instance.formats,
      'description': instance.description,
    };
