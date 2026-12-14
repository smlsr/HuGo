// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_model_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostModelListCWProxy {
  PlatformBifrostModelList items(List<PlatformBifrostModel> items);

  PlatformBifrostModelList enabledModels(List<String> enabledModels);

  PlatformBifrostModelList revision(String revision);

  PlatformBifrostModelList updatedBy(String? updatedBy);

  PlatformBifrostModelList updatedAt(DateTime? updatedAt);

  PlatformBifrostModelList auditId(String? auditId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostModelList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostModelList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostModelList call({
    List<PlatformBifrostModel> items,
    List<String> enabledModels,
    String revision,
    String? updatedBy,
    DateTime? updatedAt,
    String? auditId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostModelList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostModelList.copyWith.fieldName(...)`
class _$PlatformBifrostModelListCWProxyImpl
    implements _$PlatformBifrostModelListCWProxy {
  const _$PlatformBifrostModelListCWProxyImpl(this._value);

  final PlatformBifrostModelList _value;

  @override
  PlatformBifrostModelList items(List<PlatformBifrostModel> items) =>
      this(items: items);

  @override
  PlatformBifrostModelList enabledModels(List<String> enabledModels) =>
      this(enabledModels: enabledModels);

  @override
  PlatformBifrostModelList revision(String revision) =>
      this(revision: revision);

  @override
  PlatformBifrostModelList updatedBy(String? updatedBy) =>
      this(updatedBy: updatedBy);

  @override
  PlatformBifrostModelList updatedAt(DateTime? updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  PlatformBifrostModelList auditId(String? auditId) => this(auditId: auditId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostModelList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostModelList(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostModelList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? enabledModels = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
    Object? auditId = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostModelList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformBifrostModel>,
      enabledModels: enabledModels == const $CopyWithPlaceholder()
          ? _value.enabledModels
          // ignore: cast_nullable_to_non_nullable
          : enabledModels as List<String>,
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as String,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
      auditId: auditId == const $CopyWithPlaceholder()
          ? _value.auditId
          // ignore: cast_nullable_to_non_nullable
          : auditId as String?,
    );
  }
}

extension $PlatformBifrostModelListCopyWith on PlatformBifrostModelList {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostModelList.copyWith(...)` or like so:`instanceOfPlatformBifrostModelList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostModelListCWProxy get copyWith =>
      _$PlatformBifrostModelListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostModelList _$PlatformBifrostModelListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostModelList',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['items', 'enabled_models', 'revision'],
    );
    final val = PlatformBifrostModelList(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map(
              (e) => PlatformBifrostModel.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      enabledModels: $checkedConvert(
        'enabled_models',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      revision: $checkedConvert('revision', (v) => v as String),
      updatedBy: $checkedConvert('updated_by', (v) => v as String?),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      auditId: $checkedConvert('audit_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'enabledModels': 'enabled_models',
    'updatedBy': 'updated_by',
    'updatedAt': 'updated_at',
    'auditId': 'audit_id',
  },
);

Map<String, dynamic> _$PlatformBifrostModelListToJson(
  PlatformBifrostModelList instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'enabled_models': instance.enabledModels,
  'revision': instance.revision,
  'updated_by': ?instance.updatedBy,
  'updated_at': ?instance.updatedAt?.toIso8601String(),
  'audit_id': ?instance.auditId,
};
