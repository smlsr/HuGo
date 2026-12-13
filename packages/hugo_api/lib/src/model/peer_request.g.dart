// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'peer_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PeerRequestCWProxy {
  PeerRequest id(String id);

  PeerRequest accountId(String? accountId);

  PeerRequest dmId(String? dmId);

  PeerRequest boardPostId(String? boardPostId);

  PeerRequest assignmentId(String? assignmentId);

  PeerRequest fromAddress(String fromAddress);

  PeerRequest fromBotId(String? fromBotId);

  PeerRequest fromAccountId(String? fromAccountId);

  PeerRequest toAddress(String? toAddress);

  PeerRequest toBotId(String toBotId);

  PeerRequest channel(PeerRequestChannel channel);

  PeerRequest intent(DirectMessageIntent? intent);

  PeerRequest preview(String? preview);

  PeerRequest status(PeerRequestStatus status);

  PeerRequest decision(PeerRequestDecision? decision);

  PeerRequest requestVersion(int? requestVersion);

  PeerRequest approvalId(String? approvalId);

  PeerRequest decidedBy(String? decidedBy);

  PeerRequest decidedAt(DateTime? decidedAt);

  PeerRequest createdAt(DateTime? createdAt);

  PeerRequest expiresAt(DateTime? expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerRequest call({
    String id,
    String? accountId,
    String? dmId,
    String? boardPostId,
    String? assignmentId,
    String fromAddress,
    String? fromBotId,
    String? fromAccountId,
    String? toAddress,
    String toBotId,
    PeerRequestChannel channel,
    DirectMessageIntent? intent,
    String? preview,
    PeerRequestStatus status,
    PeerRequestDecision? decision,
    int? requestVersion,
    String? approvalId,
    String? decidedBy,
    DateTime? decidedAt,
    DateTime? createdAt,
    DateTime? expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPeerRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPeerRequest.copyWith.fieldName(...)`
class _$PeerRequestCWProxyImpl implements _$PeerRequestCWProxy {
  const _$PeerRequestCWProxyImpl(this._value);

  final PeerRequest _value;

  @override
  PeerRequest id(String id) => this(id: id);

  @override
  PeerRequest accountId(String? accountId) => this(accountId: accountId);

  @override
  PeerRequest dmId(String? dmId) => this(dmId: dmId);

  @override
  PeerRequest boardPostId(String? boardPostId) =>
      this(boardPostId: boardPostId);

  @override
  PeerRequest assignmentId(String? assignmentId) =>
      this(assignmentId: assignmentId);

  @override
  PeerRequest fromAddress(String fromAddress) => this(fromAddress: fromAddress);

  @override
  PeerRequest fromBotId(String? fromBotId) => this(fromBotId: fromBotId);

  @override
  PeerRequest fromAccountId(String? fromAccountId) =>
      this(fromAccountId: fromAccountId);

  @override
  PeerRequest toAddress(String? toAddress) => this(toAddress: toAddress);

  @override
  PeerRequest toBotId(String toBotId) => this(toBotId: toBotId);

  @override
  PeerRequest channel(PeerRequestChannel channel) => this(channel: channel);

  @override
  PeerRequest intent(DirectMessageIntent? intent) => this(intent: intent);

  @override
  PeerRequest preview(String? preview) => this(preview: preview);

  @override
  PeerRequest status(PeerRequestStatus status) => this(status: status);

  @override
  PeerRequest decision(PeerRequestDecision? decision) =>
      this(decision: decision);

  @override
  PeerRequest requestVersion(int? requestVersion) =>
      this(requestVersion: requestVersion);

  @override
  PeerRequest approvalId(String? approvalId) => this(approvalId: approvalId);

  @override
  PeerRequest decidedBy(String? decidedBy) => this(decidedBy: decidedBy);

  @override
  PeerRequest decidedAt(DateTime? decidedAt) => this(decidedAt: decidedAt);

  @override
  PeerRequest createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  PeerRequest expiresAt(DateTime? expiresAt) => this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerRequest call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? dmId = const $CopyWithPlaceholder(),
    Object? boardPostId = const $CopyWithPlaceholder(),
    Object? assignmentId = const $CopyWithPlaceholder(),
    Object? fromAddress = const $CopyWithPlaceholder(),
    Object? fromBotId = const $CopyWithPlaceholder(),
    Object? fromAccountId = const $CopyWithPlaceholder(),
    Object? toAddress = const $CopyWithPlaceholder(),
    Object? toBotId = const $CopyWithPlaceholder(),
    Object? channel = const $CopyWithPlaceholder(),
    Object? intent = const $CopyWithPlaceholder(),
    Object? preview = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? decision = const $CopyWithPlaceholder(),
    Object? requestVersion = const $CopyWithPlaceholder(),
    Object? approvalId = const $CopyWithPlaceholder(),
    Object? decidedBy = const $CopyWithPlaceholder(),
    Object? decidedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return PeerRequest(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      dmId: dmId == const $CopyWithPlaceholder()
          ? _value.dmId
          // ignore: cast_nullable_to_non_nullable
          : dmId as String?,
      boardPostId: boardPostId == const $CopyWithPlaceholder()
          ? _value.boardPostId
          // ignore: cast_nullable_to_non_nullable
          : boardPostId as String?,
      assignmentId: assignmentId == const $CopyWithPlaceholder()
          ? _value.assignmentId
          // ignore: cast_nullable_to_non_nullable
          : assignmentId as String?,
      fromAddress: fromAddress == const $CopyWithPlaceholder()
          ? _value.fromAddress
          // ignore: cast_nullable_to_non_nullable
          : fromAddress as String,
      fromBotId: fromBotId == const $CopyWithPlaceholder()
          ? _value.fromBotId
          // ignore: cast_nullable_to_non_nullable
          : fromBotId as String?,
      fromAccountId: fromAccountId == const $CopyWithPlaceholder()
          ? _value.fromAccountId
          // ignore: cast_nullable_to_non_nullable
          : fromAccountId as String?,
      toAddress: toAddress == const $CopyWithPlaceholder()
          ? _value.toAddress
          // ignore: cast_nullable_to_non_nullable
          : toAddress as String?,
      toBotId: toBotId == const $CopyWithPlaceholder()
          ? _value.toBotId
          // ignore: cast_nullable_to_non_nullable
          : toBotId as String,
      channel: channel == const $CopyWithPlaceholder()
          ? _value.channel
          // ignore: cast_nullable_to_non_nullable
          : channel as PeerRequestChannel,
      intent: intent == const $CopyWithPlaceholder()
          ? _value.intent
          // ignore: cast_nullable_to_non_nullable
          : intent as DirectMessageIntent?,
      preview: preview == const $CopyWithPlaceholder()
          ? _value.preview
          // ignore: cast_nullable_to_non_nullable
          : preview as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PeerRequestStatus,
      decision: decision == const $CopyWithPlaceholder()
          ? _value.decision
          // ignore: cast_nullable_to_non_nullable
          : decision as PeerRequestDecision?,
      requestVersion: requestVersion == const $CopyWithPlaceholder()
          ? _value.requestVersion
          // ignore: cast_nullable_to_non_nullable
          : requestVersion as int?,
      approvalId: approvalId == const $CopyWithPlaceholder()
          ? _value.approvalId
          // ignore: cast_nullable_to_non_nullable
          : approvalId as String?,
      decidedBy: decidedBy == const $CopyWithPlaceholder()
          ? _value.decidedBy
          // ignore: cast_nullable_to_non_nullable
          : decidedBy as String?,
      decidedAt: decidedAt == const $CopyWithPlaceholder()
          ? _value.decidedAt
          // ignore: cast_nullable_to_non_nullable
          : decidedAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
    );
  }
}

extension $PeerRequestCopyWith on PeerRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPeerRequest.copyWith(...)` or like so:`instanceOfPeerRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PeerRequestCWProxy get copyWith => _$PeerRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PeerRequest _$PeerRequestFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PeerRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'from_address',
        'to_bot_id',
        'channel',
        'status',
      ],
    );
    final val = PeerRequest(
      id: $checkedConvert('id', (v) => v as String),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      dmId: $checkedConvert('dm_id', (v) => v as String?),
      boardPostId: $checkedConvert('board_post_id', (v) => v as String?),
      assignmentId: $checkedConvert('assignment_id', (v) => v as String?),
      fromAddress: $checkedConvert('from_address', (v) => v as String),
      fromBotId: $checkedConvert('from_bot_id', (v) => v as String?),
      fromAccountId: $checkedConvert('from_account_id', (v) => v as String?),
      toAddress: $checkedConvert('to_address', (v) => v as String?),
      toBotId: $checkedConvert('to_bot_id', (v) => v as String),
      channel: $checkedConvert(
        'channel',
        (v) => $enumDecode(_$PeerRequestChannelEnumMap, v),
      ),
      intent: $checkedConvert(
        'intent',
        (v) => $enumDecodeNullable(_$DirectMessageIntentEnumMap, v),
      ),
      preview: $checkedConvert('preview', (v) => v as String?),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$PeerRequestStatusEnumMap, v),
      ),
      decision: $checkedConvert(
        'decision',
        (v) => $enumDecodeNullable(_$PeerRequestDecisionEnumMap, v),
      ),
      requestVersion: $checkedConvert(
        'request_version',
        (v) => (v as num?)?.toInt(),
      ),
      approvalId: $checkedConvert('approval_id', (v) => v as String?),
      decidedBy: $checkedConvert('decided_by', (v) => v as String?),
      decidedAt: $checkedConvert(
        'decided_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'dmId': 'dm_id',
    'boardPostId': 'board_post_id',
    'assignmentId': 'assignment_id',
    'fromAddress': 'from_address',
    'fromBotId': 'from_bot_id',
    'fromAccountId': 'from_account_id',
    'toAddress': 'to_address',
    'toBotId': 'to_bot_id',
    'requestVersion': 'request_version',
    'approvalId': 'approval_id',
    'decidedBy': 'decided_by',
    'decidedAt': 'decided_at',
    'createdAt': 'created_at',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$PeerRequestToJson(PeerRequest instance) =>
    <String, dynamic>{
      'id': instance.id,
      'account_id': ?instance.accountId,
      'dm_id': ?instance.dmId,
      'board_post_id': ?instance.boardPostId,
      'assignment_id': ?instance.assignmentId,
      'from_address': instance.fromAddress,
      'from_bot_id': ?instance.fromBotId,
      'from_account_id': ?instance.fromAccountId,
      'to_address': ?instance.toAddress,
      'to_bot_id': instance.toBotId,
      'channel': _$PeerRequestChannelEnumMap[instance.channel]!,
      'intent': ?_$DirectMessageIntentEnumMap[instance.intent],
      'preview': ?instance.preview,
      'status': _$PeerRequestStatusEnumMap[instance.status]!,
      'decision': ?_$PeerRequestDecisionEnumMap[instance.decision],
      'request_version': ?instance.requestVersion,
      'approval_id': ?instance.approvalId,
      'decided_by': ?instance.decidedBy,
      'decided_at': ?instance.decidedAt?.toIso8601String(),
      'created_at': ?instance.createdAt?.toIso8601String(),
      'expires_at': ?instance.expiresAt?.toIso8601String(),
    };

const _$PeerRequestChannelEnumMap = {
  PeerRequestChannel.directMessage: 'direct_message',
  PeerRequestChannel.boardMention: 'board_mention',
  PeerRequestChannel.delegate: 'delegate',
  PeerRequestChannel.messageBot: 'message_bot',
  PeerRequestChannel.boardJoin: 'board_join',
};

const _$DirectMessageIntentEnumMap = {
  DirectMessageIntent.request: 'request',
  DirectMessageIntent.question: 'question',
  DirectMessageIntent.result: 'result',
  DirectMessageIntent.status: 'status',
  DirectMessageIntent.fyi: 'fyi',
};

const _$PeerRequestStatusEnumMap = {
  PeerRequestStatus.pending: 'pending',
  PeerRequestStatus.approved: 'approved',
  PeerRequestStatus.denied: 'denied',
  PeerRequestStatus.blocked: 'blocked',
  PeerRequestStatus.expired: 'expired',
};

const _$PeerRequestDecisionEnumMap = {
  PeerRequestDecision.allowOnce: 'allow_once',
  PeerRequestDecision.alwaysAllow: 'always_allow',
  PeerRequestDecision.deny: 'deny',
  PeerRequestDecision.block: 'block',
};
