// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_tool_binding.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseToolBindingCWProxy {
  ShowcaseToolBinding name(String name);

  ShowcaseToolBinding integration(String? integration);

  ShowcaseToolBinding tool(String tool);

  ShowcaseToolBinding builtin(bool builtin);

  ShowcaseToolBinding kind(String kind);

  ShowcaseToolBinding readOnly(bool readOnly);

  ShowcaseToolBinding catalogAsk(bool catalogAsk);

  ShowcaseToolBinding purpose(String purpose);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseToolBinding(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseToolBinding(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseToolBinding call({
    String name,
    String? integration,
    String tool,
    bool builtin,
    String kind,
    bool readOnly,
    bool catalogAsk,
    String purpose,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseToolBinding.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseToolBinding.copyWith.fieldName(...)`
class _$ShowcaseToolBindingCWProxyImpl implements _$ShowcaseToolBindingCWProxy {
  const _$ShowcaseToolBindingCWProxyImpl(this._value);

  final ShowcaseToolBinding _value;

  @override
  ShowcaseToolBinding name(String name) => this(name: name);

  @override
  ShowcaseToolBinding integration(String? integration) =>
      this(integration: integration);

  @override
  ShowcaseToolBinding tool(String tool) => this(tool: tool);

  @override
  ShowcaseToolBinding builtin(bool builtin) => this(builtin: builtin);

  @override
  ShowcaseToolBinding kind(String kind) => this(kind: kind);

  @override
  ShowcaseToolBinding readOnly(bool readOnly) => this(readOnly: readOnly);

  @override
  ShowcaseToolBinding catalogAsk(bool catalogAsk) =>
      this(catalogAsk: catalogAsk);

  @override
  ShowcaseToolBinding purpose(String purpose) => this(purpose: purpose);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseToolBinding(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseToolBinding(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseToolBinding call({
    Object? name = const $CopyWithPlaceholder(),
    Object? integration = const $CopyWithPlaceholder(),
    Object? tool = const $CopyWithPlaceholder(),
    Object? builtin = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? readOnly = const $CopyWithPlaceholder(),
    Object? catalogAsk = const $CopyWithPlaceholder(),
    Object? purpose = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseToolBinding(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      integration: integration == const $CopyWithPlaceholder()
          ? _value.integration
          // ignore: cast_nullable_to_non_nullable
          : integration as String?,
      tool: tool == const $CopyWithPlaceholder()
          ? _value.tool
          // ignore: cast_nullable_to_non_nullable
          : tool as String,
      builtin: builtin == const $CopyWithPlaceholder()
          ? _value.builtin
          // ignore: cast_nullable_to_non_nullable
          : builtin as bool,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String,
      readOnly: readOnly == const $CopyWithPlaceholder()
          ? _value.readOnly
          // ignore: cast_nullable_to_non_nullable
          : readOnly as bool,
      catalogAsk: catalogAsk == const $CopyWithPlaceholder()
          ? _value.catalogAsk
          // ignore: cast_nullable_to_non_nullable
          : catalogAsk as bool,
      purpose: purpose == const $CopyWithPlaceholder()
          ? _value.purpose
          // ignore: cast_nullable_to_non_nullable
          : purpose as String,
    );
  }
}

extension $ShowcaseToolBindingCopyWith on ShowcaseToolBinding {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseToolBinding.copyWith(...)` or like so:`instanceOfShowcaseToolBinding.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseToolBindingCWProxy get copyWith =>
      _$ShowcaseToolBindingCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseToolBinding _$ShowcaseToolBindingFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ShowcaseToolBinding',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'name',
            'tool',
            'builtin',
            'kind',
            'read_only',
            'catalog_ask',
            'purpose',
          ],
        );
        final val = ShowcaseToolBinding(
          name: $checkedConvert('name', (v) => v as String),
          integration: $checkedConvert('integration', (v) => v as String?),
          tool: $checkedConvert('tool', (v) => v as String),
          builtin: $checkedConvert('builtin', (v) => v as bool),
          kind: $checkedConvert('kind', (v) => v as String),
          readOnly: $checkedConvert('read_only', (v) => v as bool),
          catalogAsk: $checkedConvert('catalog_ask', (v) => v as bool),
          purpose: $checkedConvert('purpose', (v) => v as String),
        );
        return val;
      },
      fieldKeyMap: const {'readOnly': 'read_only', 'catalogAsk': 'catalog_ask'},
    );

Map<String, dynamic> _$ShowcaseToolBindingToJson(
  ShowcaseToolBinding instance,
) => <String, dynamic>{
  'name': instance.name,
  'integration': ?instance.integration,
  'tool': instance.tool,
  'builtin': instance.builtin,
  'kind': instance.kind,
  'read_only': instance.readOnly,
  'catalog_ask': instance.catalogAsk,
  'purpose': instance.purpose,
};
