// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'selectable_model_catalog.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SelectableModelCatalogCWProxy {
  SelectableModelCatalog items(List<SelectionCandidate> items);

  SelectableModelCatalog effectivePolicy(EffectiveModelPolicy effectivePolicy);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectableModelCatalog(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectableModelCatalog(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectableModelCatalog call({
    List<SelectionCandidate> items,
    EffectiveModelPolicy effectivePolicy,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSelectableModelCatalog.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSelectableModelCatalog.copyWith.fieldName(...)`
class _$SelectableModelCatalogCWProxyImpl
    implements _$SelectableModelCatalogCWProxy {
  const _$SelectableModelCatalogCWProxyImpl(this._value);

  final SelectableModelCatalog _value;

  @override
  SelectableModelCatalog items(List<SelectionCandidate> items) =>
      this(items: items);

  @override
  SelectableModelCatalog effectivePolicy(
    EffectiveModelPolicy effectivePolicy,
  ) => this(effectivePolicy: effectivePolicy);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectableModelCatalog(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectableModelCatalog(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectableModelCatalog call({
    Object? items = const $CopyWithPlaceholder(),
    Object? effectivePolicy = const $CopyWithPlaceholder(),
  }) {
    return SelectableModelCatalog(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<SelectionCandidate>,
      effectivePolicy: effectivePolicy == const $CopyWithPlaceholder()
          ? _value.effectivePolicy
          // ignore: cast_nullable_to_non_nullable
          : effectivePolicy as EffectiveModelPolicy,
    );
  }
}

extension $SelectableModelCatalogCopyWith on SelectableModelCatalog {
  /// Returns a callable class that can be used as follows: `instanceOfSelectableModelCatalog.copyWith(...)` or like so:`instanceOfSelectableModelCatalog.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SelectableModelCatalogCWProxy get copyWith =>
      _$SelectableModelCatalogCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SelectableModelCatalog _$SelectableModelCatalogFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SelectableModelCatalog',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items', 'effective_policy']);
    final val = SelectableModelCatalog(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => SelectionCandidate.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      effectivePolicy: $checkedConvert(
        'effective_policy',
        (v) => EffectiveModelPolicy.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'effectivePolicy': 'effective_policy'},
);

Map<String, dynamic> _$SelectableModelCatalogToJson(
  SelectableModelCatalog instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'effective_policy': instance.effectivePolicy.toJson(),
};
