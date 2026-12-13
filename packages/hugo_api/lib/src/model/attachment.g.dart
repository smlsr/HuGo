// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'attachment.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AttachmentCWProxy {
  Attachment id(String id);

  Attachment accountId(String? accountId);

  Attachment botId(String? botId);

  Attachment runId(String? runId);

  Attachment conversationId(String? conversationId);

  Attachment assignmentId(String? assignmentId);

  Attachment routineId(String? routineId);

  Attachment routineFireId(String? routineFireId);

  Attachment boardPostId(String? boardPostId);

  Attachment dmMessageId(String? dmMessageId);

  Attachment transferId(String? transferId);

  Attachment direction(AttachmentDirection direction);

  Attachment role(AttachmentRole role);

  Attachment source_(AttachmentSource source_);

  Attachment filename(String filename);

  Attachment mimeType(String mimeType);

  Attachment sizeBytes(int sizeBytes);

  Attachment sha256(String sha256);

  Attachment label(String? label);

  Attachment standing(bool? standing);

  Attachment createdByKind(AttachmentCreatedByKindEnum? createdByKind);

  Attachment createdById(String? createdById);

  Attachment tainted(bool? tainted);

  Attachment createdAt(DateTime? createdAt);

  Attachment deletedAt(DateTime? deletedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Attachment(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Attachment(...).copyWith(id: 12, name: "My name")
  /// ````
  Attachment call({
    String id,
    String? accountId,
    String? botId,
    String? runId,
    String? conversationId,
    String? assignmentId,
    String? routineId,
    String? routineFireId,
    String? boardPostId,
    String? dmMessageId,
    String? transferId,
    AttachmentDirection direction,
    AttachmentRole role,
    AttachmentSource source_,
    String filename,
    String mimeType,
    int sizeBytes,
    String sha256,
    String? label,
    bool? standing,
    AttachmentCreatedByKindEnum? createdByKind,
    String? createdById,
    bool? tainted,
    DateTime? createdAt,
    DateTime? deletedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAttachment.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAttachment.copyWith.fieldName(...)`
class _$AttachmentCWProxyImpl implements _$AttachmentCWProxy {
  const _$AttachmentCWProxyImpl(this._value);

  final Attachment _value;

  @override
  Attachment id(String id) => this(id: id);

  @override
  Attachment accountId(String? accountId) => this(accountId: accountId);

  @override
  Attachment botId(String? botId) => this(botId: botId);

  @override
  Attachment runId(String? runId) => this(runId: runId);

  @override
  Attachment conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  Attachment assignmentId(String? assignmentId) =>
      this(assignmentId: assignmentId);

  @override
  Attachment routineId(String? routineId) => this(routineId: routineId);

  @override
  Attachment routineFireId(String? routineFireId) =>
      this(routineFireId: routineFireId);

  @override
  Attachment boardPostId(String? boardPostId) => this(boardPostId: boardPostId);

  @override
  Attachment dmMessageId(String? dmMessageId) => this(dmMessageId: dmMessageId);

  @override
  Attachment transferId(String? transferId) => this(transferId: transferId);

  @override
  Attachment direction(AttachmentDirection direction) =>
      this(direction: direction);

  @override
  Attachment role(AttachmentRole role) => this(role: role);

  @override
  Attachment source_(AttachmentSource source_) => this(source_: source_);

  @override
  Attachment filename(String filename) => this(filename: filename);

  @override
  Attachment mimeType(String mimeType) => this(mimeType: mimeType);

  @override
  Attachment sizeBytes(int sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  Attachment sha256(String sha256) => this(sha256: sha256);

  @override
  Attachment label(String? label) => this(label: label);

  @override
  Attachment standing(bool? standing) => this(standing: standing);

  @override
  Attachment createdByKind(AttachmentCreatedByKindEnum? createdByKind) =>
      this(createdByKind: createdByKind);

  @override
  Attachment createdById(String? createdById) => this(createdById: createdById);

  @override
  Attachment tainted(bool? tainted) => this(tainted: tainted);

  @override
  Attachment createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  Attachment deletedAt(DateTime? deletedAt) => this(deletedAt: deletedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Attachment(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Attachment(...).copyWith(id: 12, name: "My name")
  /// ````
  Attachment call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? assignmentId = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? routineFireId = const $CopyWithPlaceholder(),
    Object? boardPostId = const $CopyWithPlaceholder(),
    Object? dmMessageId = const $CopyWithPlaceholder(),
    Object? transferId = const $CopyWithPlaceholder(),
    Object? direction = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? filename = const $CopyWithPlaceholder(),
    Object? mimeType = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? label = const $CopyWithPlaceholder(),
    Object? standing = const $CopyWithPlaceholder(),
    Object? createdByKind = const $CopyWithPlaceholder(),
    Object? createdById = const $CopyWithPlaceholder(),
    Object? tainted = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? deletedAt = const $CopyWithPlaceholder(),
  }) {
    return Attachment(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      assignmentId: assignmentId == const $CopyWithPlaceholder()
          ? _value.assignmentId
          // ignore: cast_nullable_to_non_nullable
          : assignmentId as String?,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      routineFireId: routineFireId == const $CopyWithPlaceholder()
          ? _value.routineFireId
          // ignore: cast_nullable_to_non_nullable
          : routineFireId as String?,
      boardPostId: boardPostId == const $CopyWithPlaceholder()
          ? _value.boardPostId
          // ignore: cast_nullable_to_non_nullable
          : boardPostId as String?,
      dmMessageId: dmMessageId == const $CopyWithPlaceholder()
          ? _value.dmMessageId
          // ignore: cast_nullable_to_non_nullable
          : dmMessageId as String?,
      transferId: transferId == const $CopyWithPlaceholder()
          ? _value.transferId
          // ignore: cast_nullable_to_non_nullable
          : transferId as String?,
      direction: direction == const $CopyWithPlaceholder()
          ? _value.direction
          // ignore: cast_nullable_to_non_nullable
          : direction as AttachmentDirection,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as AttachmentRole,
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as AttachmentSource,
      filename: filename == const $CopyWithPlaceholder()
          ? _value.filename
          // ignore: cast_nullable_to_non_nullable
          : filename as String,
      mimeType: mimeType == const $CopyWithPlaceholder()
          ? _value.mimeType
          // ignore: cast_nullable_to_non_nullable
          : mimeType as String,
      sizeBytes: sizeBytes == const $CopyWithPlaceholder()
          ? _value.sizeBytes
          // ignore: cast_nullable_to_non_nullable
          : sizeBytes as int,
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String,
      label: label == const $CopyWithPlaceholder()
          ? _value.label
          // ignore: cast_nullable_to_non_nullable
          : label as String?,
      standing: standing == const $CopyWithPlaceholder()
          ? _value.standing
          // ignore: cast_nullable_to_non_nullable
          : standing as bool?,
      createdByKind: createdByKind == const $CopyWithPlaceholder()
          ? _value.createdByKind
          // ignore: cast_nullable_to_non_nullable
          : createdByKind as AttachmentCreatedByKindEnum?,
      createdById: createdById == const $CopyWithPlaceholder()
          ? _value.createdById
          // ignore: cast_nullable_to_non_nullable
          : createdById as String?,
      tainted: tainted == const $CopyWithPlaceholder()
          ? _value.tainted
          // ignore: cast_nullable_to_non_nullable
          : tainted as bool?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
      deletedAt: deletedAt == const $CopyWithPlaceholder()
          ? _value.deletedAt
          // ignore: cast_nullable_to_non_nullable
          : deletedAt as DateTime?,
    );
  }
}

extension $AttachmentCopyWith on Attachment {
  /// Returns a callable class that can be used as follows: `instanceOfAttachment.copyWith(...)` or like so:`instanceOfAttachment.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AttachmentCWProxy get copyWith => _$AttachmentCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Attachment _$AttachmentFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Attachment',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'direction',
        'role',
        'source',
        'filename',
        'mime_type',
        'size_bytes',
        'sha256',
      ],
    );
    final val = Attachment(
      id: $checkedConvert('id', (v) => v as String),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      assignmentId: $checkedConvert('assignment_id', (v) => v as String?),
      routineId: $checkedConvert('routine_id', (v) => v as String?),
      routineFireId: $checkedConvert('routine_fire_id', (v) => v as String?),
      boardPostId: $checkedConvert('board_post_id', (v) => v as String?),
      dmMessageId: $checkedConvert('dm_message_id', (v) => v as String?),
      transferId: $checkedConvert('transfer_id', (v) => v as String?),
      direction: $checkedConvert(
        'direction',
        (v) => $enumDecode(_$AttachmentDirectionEnumMap, v),
      ),
      role: $checkedConvert(
        'role',
        (v) => $enumDecode(_$AttachmentRoleEnumMap, v),
      ),
      source_: $checkedConvert(
        'source',
        (v) => $enumDecode(_$AttachmentSourceEnumMap, v),
      ),
      filename: $checkedConvert('filename', (v) => v as String),
      mimeType: $checkedConvert('mime_type', (v) => v as String),
      sizeBytes: $checkedConvert('size_bytes', (v) => (v as num).toInt()),
      sha256: $checkedConvert('sha256', (v) => v as String),
      label: $checkedConvert('label', (v) => v as String?),
      standing: $checkedConvert('standing', (v) => v as bool?),
      createdByKind: $checkedConvert(
        'created_by_kind',
        (v) => $enumDecodeNullable(_$AttachmentCreatedByKindEnumEnumMap, v),
      ),
      createdById: $checkedConvert('created_by_id', (v) => v as String?),
      tainted: $checkedConvert('tainted', (v) => v as bool?),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      deletedAt: $checkedConvert(
        'deleted_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'botId': 'bot_id',
    'runId': 'run_id',
    'conversationId': 'conversation_id',
    'assignmentId': 'assignment_id',
    'routineId': 'routine_id',
    'routineFireId': 'routine_fire_id',
    'boardPostId': 'board_post_id',
    'dmMessageId': 'dm_message_id',
    'transferId': 'transfer_id',
    'source_': 'source',
    'mimeType': 'mime_type',
    'sizeBytes': 'size_bytes',
    'createdByKind': 'created_by_kind',
    'createdById': 'created_by_id',
    'createdAt': 'created_at',
    'deletedAt': 'deleted_at',
  },
);

Map<String, dynamic> _$AttachmentToJson(Attachment instance) =>
    <String, dynamic>{
      'id': instance.id,
      'account_id': ?instance.accountId,
      'bot_id': ?instance.botId,
      'run_id': ?instance.runId,
      'conversation_id': ?instance.conversationId,
      'assignment_id': ?instance.assignmentId,
      'routine_id': ?instance.routineId,
      'routine_fire_id': ?instance.routineFireId,
      'board_post_id': ?instance.boardPostId,
      'dm_message_id': ?instance.dmMessageId,
      'transfer_id': ?instance.transferId,
      'direction': _$AttachmentDirectionEnumMap[instance.direction]!,
      'role': _$AttachmentRoleEnumMap[instance.role]!,
      'source': _$AttachmentSourceEnumMap[instance.source_]!,
      'filename': instance.filename,
      'mime_type': instance.mimeType,
      'size_bytes': instance.sizeBytes,
      'sha256': instance.sha256,
      'label': ?instance.label,
      'standing': ?instance.standing,
      'created_by_kind':
          ?_$AttachmentCreatedByKindEnumEnumMap[instance.createdByKind],
      'created_by_id': ?instance.createdById,
      'tainted': ?instance.tainted,
      'created_at': ?instance.createdAt?.toIso8601String(),
      'deleted_at': ?instance.deletedAt?.toIso8601String(),
    };

const _$AttachmentDirectionEnumMap = {
  AttachmentDirection.input: 'input',
  AttachmentDirection.output: 'output',
};

const _$AttachmentRoleEnumMap = {
  AttachmentRole.input: 'input',
  AttachmentRole.artifact: 'artifact',
  AttachmentRole.report: 'report',
  AttachmentRole.screenshot: 'screenshot',
  AttachmentRole.toolResult: 'tool_result',
  AttachmentRole.export_: 'export',
  AttachmentRole.transferBundle: 'transfer_bundle',
};

const _$AttachmentSourceEnumMap = {
  AttachmentSource.user: 'user',
  AttachmentSource.tool: 'tool',
  AttachmentSource.routineContext: 'routine_context',
  AttachmentSource.routineOutput: 'routine_output',
  AttachmentSource.a2a: 'a2a',
  AttachmentSource.board: 'board',
  AttachmentSource.directMessage: 'direct_message',
  AttachmentSource.transfer: 'transfer',
};

const _$AttachmentCreatedByKindEnumEnumMap = {
  AttachmentCreatedByKindEnum.user: 'user',
  AttachmentCreatedByKindEnum.bot: 'bot',
  AttachmentCreatedByKindEnum.system: 'system',
};
