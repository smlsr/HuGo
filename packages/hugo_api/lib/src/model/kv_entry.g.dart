// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'kv_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KVEntryCWProxy {
  KVEntry namespace(KVNamespace namespace);

  KVEntry key(String key);

  KVEntry botId(String? botId);

  KVEntry taskSlug(String? taskSlug);

  KVEntry value(Object? value);

  KVEntry valueType(KVValueType valueType);

  KVEntry version(int version);

  KVEntry pinned(bool? pinned);

  KVEntry provenance(KVProvenance? provenance);

  KVEntry tainted(bool? tainted);

  KVEntry ttlSeconds(int? ttlSeconds);

  KVEntry expiresAt(DateTime? expiresAt);

  KVEntry tags(List<String>? tags);

  KVEntry sizeBytes(int? sizeBytes);

  KVEntry updatedByKind(KVEntryUpdatedByKindEnum? updatedByKind);

  KVEntry updatedById(String? updatedById);

  KVEntry createdAt(DateTime? createdAt);

  KVEntry updatedAt(DateTime? updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KVEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KVEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  KVEntry call({
    KVNamespace namespace,
    String key,
    String? botId,
    String? taskSlug,
    Object? value,
    KVValueType valueType,
    int version,
    bool? pinned,
    KVProvenance? provenance,
    bool? tainted,
    int? ttlSeconds,
    DateTime? expiresAt,
    List<String>? tags,
    int? sizeBytes,
    KVEntryUpdatedByKindEnum? updatedByKind,
    String? updatedById,
    DateTime? createdAt,
    DateTime? updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKVEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKVEntry.copyWith.fieldName(...)`
class _$KVEntryCWProxyImpl implements _$KVEntryCWProxy {
  const _$KVEntryCWProxyImpl(this._value);

  final KVEntry _value;

  @override
  KVEntry namespace(KVNamespace namespace) => this(namespace: namespace);

  @override
  KVEntry key(String key) => this(key: key);

  @override
  KVEntry botId(String? botId) => this(botId: botId);

  @override
  KVEntry taskSlug(String? taskSlug) => this(taskSlug: taskSlug);

  @override
  KVEntry value(Object? value) => this(value: value);

  @override
  KVEntry valueType(KVValueType valueType) => this(valueType: valueType);

  @override
  KVEntry version(int version) => this(version: version);

  @override
  KVEntry pinned(bool? pinned) => this(pinned: pinned);

  @override
  KVEntry provenance(KVProvenance? provenance) => this(provenance: provenance);

  @override
  KVEntry tainted(bool? tainted) => this(tainted: tainted);

  @override
  KVEntry ttlSeconds(int? ttlSeconds) => this(ttlSeconds: ttlSeconds);

  @override
  KVEntry expiresAt(DateTime? expiresAt) => this(expiresAt: expiresAt);

  @override
  KVEntry tags(List<String>? tags) => this(tags: tags);

  @override
  KVEntry sizeBytes(int? sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  KVEntry updatedByKind(KVEntryUpdatedByKindEnum? updatedByKind) =>
      this(updatedByKind: updatedByKind);

  @override
  KVEntry updatedById(String? updatedById) => this(updatedById: updatedById);

  @override
  KVEntry createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  KVEntry updatedAt(DateTime? updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KVEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KVEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  KVEntry call({
    Object? namespace = const $CopyWithPlaceholder(),
    Object? key = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? taskSlug = const $CopyWithPlaceholder(),
    Object? value = const $CopyWithPlaceholder(),
    Object? valueType = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? pinned = const $CopyWithPlaceholder(),
    Object? provenance = const $CopyWithPlaceholder(),
    Object? tainted = const $CopyWithPlaceholder(),
    Object? ttlSeconds = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? tags = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
    Object? updatedByKind = const $CopyWithPlaceholder(),
    Object? updatedById = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return KVEntry(
      namespace: namespace == const $CopyWithPlaceholder()
          ? _value.namespace
          // ignore: cast_nullable_to_non_nullable
          : namespace as KVNamespace,
      key: key == const $CopyWithPlaceholder()
          ? _value.key
          // ignore: cast_nullable_to_non_nullable
          : key as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      taskSlug: taskSlug == const $CopyWithPlaceholder()
          ? _value.taskSlug
          // ignore: cast_nullable_to_non_nullable
          : taskSlug as String?,
      value: value == const $CopyWithPlaceholder()
          ? _value.value
          // ignore: cast_nullable_to_non_nullable
          : value as Object?,
      valueType: valueType == const $CopyWithPlaceholder()
          ? _value.valueType
          // ignore: cast_nullable_to_non_nullable
          : valueType as KVValueType,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      pinned: pinned == const $CopyWithPlaceholder()
          ? _value.pinned
          // ignore: cast_nullable_to_non_nullable
          : pinned as bool?,
      provenance: provenance == const $CopyWithPlaceholder()
          ? _value.provenance
          // ignore: cast_nullable_to_non_nullable
          : provenance as KVProvenance?,
      tainted: tainted == const $CopyWithPlaceholder()
          ? _value.tainted
          // ignore: cast_nullable_to_non_nullable
          : tainted as bool?,
      ttlSeconds: ttlSeconds == const $CopyWithPlaceholder()
          ? _value.ttlSeconds
          // ignore: cast_nullable_to_non_nullable
          : ttlSeconds as int?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
      tags: tags == const $CopyWithPlaceholder()
          ? _value.tags
          // ignore: cast_nullable_to_non_nullable
          : tags as List<String>?,
      sizeBytes: sizeBytes == const $CopyWithPlaceholder()
          ? _value.sizeBytes
          // ignore: cast_nullable_to_non_nullable
          : sizeBytes as int?,
      updatedByKind: updatedByKind == const $CopyWithPlaceholder()
          ? _value.updatedByKind
          // ignore: cast_nullable_to_non_nullable
          : updatedByKind as KVEntryUpdatedByKindEnum?,
      updatedById: updatedById == const $CopyWithPlaceholder()
          ? _value.updatedById
          // ignore: cast_nullable_to_non_nullable
          : updatedById as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
    );
  }
}

extension $KVEntryCopyWith on KVEntry {
  /// Returns a callable class that can be used as follows: `instanceOfKVEntry.copyWith(...)` or like so:`instanceOfKVEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KVEntryCWProxy get copyWith => _$KVEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KVEntry _$KVEntryFromJson(Map<String, dynamic> json) => $checkedCreate(
  'KVEntry',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'namespace',
        'key',
        'value',
        'value_type',
        'version',
      ],
    );
    final val = KVEntry(
      namespace: $checkedConvert(
        'namespace',
        (v) => $enumDecode(_$KVNamespaceEnumMap, v),
      ),
      key: $checkedConvert('key', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      taskSlug: $checkedConvert('task_slug', (v) => v as String?),
      value: $checkedConvert('value', (v) => v),
      valueType: $checkedConvert(
        'value_type',
        (v) => $enumDecode(_$KVValueTypeEnumMap, v),
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      pinned: $checkedConvert('pinned', (v) => v as bool?),
      provenance: $checkedConvert(
        'provenance',
        (v) => $enumDecodeNullable(_$KVProvenanceEnumMap, v),
      ),
      tainted: $checkedConvert('tainted', (v) => v as bool?),
      ttlSeconds: $checkedConvert('ttl_seconds', (v) => (v as num?)?.toInt()),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      tags: $checkedConvert(
        'tags',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      sizeBytes: $checkedConvert('size_bytes', (v) => (v as num?)?.toInt()),
      updatedByKind: $checkedConvert(
        'updated_by_kind',
        (v) => $enumDecodeNullable(_$KVEntryUpdatedByKindEnumEnumMap, v),
      ),
      updatedById: $checkedConvert('updated_by_id', (v) => v as String?),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'taskSlug': 'task_slug',
    'valueType': 'value_type',
    'ttlSeconds': 'ttl_seconds',
    'expiresAt': 'expires_at',
    'sizeBytes': 'size_bytes',
    'updatedByKind': 'updated_by_kind',
    'updatedById': 'updated_by_id',
    'createdAt': 'created_at',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$KVEntryToJson(KVEntry instance) => <String, dynamic>{
  'namespace': _$KVNamespaceEnumMap[instance.namespace]!,
  'key': instance.key,
  'bot_id': ?instance.botId,
  'task_slug': ?instance.taskSlug,
  'value': instance.value,
  'value_type': _$KVValueTypeEnumMap[instance.valueType]!,
  'version': instance.version,
  'pinned': ?instance.pinned,
  'provenance': ?_$KVProvenanceEnumMap[instance.provenance],
  'tainted': ?instance.tainted,
  'ttl_seconds': ?instance.ttlSeconds,
  'expires_at': ?instance.expiresAt?.toIso8601String(),
  'tags': ?instance.tags,
  'size_bytes': ?instance.sizeBytes,
  'updated_by_kind': ?_$KVEntryUpdatedByKindEnumEnumMap[instance.updatedByKind],
  'updated_by_id': ?instance.updatedById,
  'created_at': ?instance.createdAt?.toIso8601String(),
  'updated_at': ?instance.updatedAt?.toIso8601String(),
};

const _$KVNamespaceEnumMap = {
  KVNamespace.bot: 'bot',
  KVNamespace.task: 'task',
  KVNamespace.account: 'account',
};

const _$KVValueTypeEnumMap = {
  KVValueType.string: 'string',
  KVValueType.number: 'number',
  KVValueType.boolean: 'boolean',
  KVValueType.json: 'json',
  KVValueType.datetime: 'datetime',
  KVValueType.list: 'list',
};

const _$KVProvenanceEnumMap = {
  KVProvenance.person: 'person',
  KVProvenance.bot: 'bot',
  KVProvenance.import_: 'import',
  KVProvenance.routine: 'routine',
  KVProvenance.a2a: 'a2a',
};

const _$KVEntryUpdatedByKindEnumEnumMap = {
  KVEntryUpdatedByKindEnum.user: 'user',
  KVEntryUpdatedByKindEnum.bot: 'bot',
  KVEntryUpdatedByKindEnum.system: 'system',
};
