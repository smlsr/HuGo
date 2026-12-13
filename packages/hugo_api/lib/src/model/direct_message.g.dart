// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageCWProxy {
  DirectMessage id(String id);

  DirectMessage accountId(String? accountId);

  DirectMessage initiator(AgentEndpoint initiator);

  DirectMessage recipient(AgentEndpoint recipient);

  DirectMessage status(DirectMessageStatus status);

  DirectMessage crossAccount(bool? crossAccount);

  DirectMessage messageCount(int? messageCount);

  DirectMessage hop(int? hop);

  DirectMessage lastMessageAt(DateTime? lastMessageAt);

  DirectMessage closedAt(DateTime? closedAt);

  DirectMessage createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessage(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessage call({
    String id,
    String? accountId,
    AgentEndpoint initiator,
    AgentEndpoint recipient,
    DirectMessageStatus status,
    bool? crossAccount,
    int? messageCount,
    int? hop,
    DateTime? lastMessageAt,
    DateTime? closedAt,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessage.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessage.copyWith.fieldName(...)`
class _$DirectMessageCWProxyImpl implements _$DirectMessageCWProxy {
  const _$DirectMessageCWProxyImpl(this._value);

  final DirectMessage _value;

  @override
  DirectMessage id(String id) => this(id: id);

  @override
  DirectMessage accountId(String? accountId) => this(accountId: accountId);

  @override
  DirectMessage initiator(AgentEndpoint initiator) =>
      this(initiator: initiator);

  @override
  DirectMessage recipient(AgentEndpoint recipient) =>
      this(recipient: recipient);

  @override
  DirectMessage status(DirectMessageStatus status) => this(status: status);

  @override
  DirectMessage crossAccount(bool? crossAccount) =>
      this(crossAccount: crossAccount);

  @override
  DirectMessage messageCount(int? messageCount) =>
      this(messageCount: messageCount);

  @override
  DirectMessage hop(int? hop) => this(hop: hop);

  @override
  DirectMessage lastMessageAt(DateTime? lastMessageAt) =>
      this(lastMessageAt: lastMessageAt);

  @override
  DirectMessage closedAt(DateTime? closedAt) => this(closedAt: closedAt);

  @override
  DirectMessage createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessage(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessage(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessage call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? initiator = const $CopyWithPlaceholder(),
    Object? recipient = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? crossAccount = const $CopyWithPlaceholder(),
    Object? messageCount = const $CopyWithPlaceholder(),
    Object? hop = const $CopyWithPlaceholder(),
    Object? lastMessageAt = const $CopyWithPlaceholder(),
    Object? closedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return DirectMessage(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      initiator: initiator == const $CopyWithPlaceholder()
          ? _value.initiator
          // ignore: cast_nullable_to_non_nullable
          : initiator as AgentEndpoint,
      recipient: recipient == const $CopyWithPlaceholder()
          ? _value.recipient
          // ignore: cast_nullable_to_non_nullable
          : recipient as AgentEndpoint,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as DirectMessageStatus,
      crossAccount: crossAccount == const $CopyWithPlaceholder()
          ? _value.crossAccount
          // ignore: cast_nullable_to_non_nullable
          : crossAccount as bool?,
      messageCount: messageCount == const $CopyWithPlaceholder()
          ? _value.messageCount
          // ignore: cast_nullable_to_non_nullable
          : messageCount as int?,
      hop: hop == const $CopyWithPlaceholder()
          ? _value.hop
          // ignore: cast_nullable_to_non_nullable
          : hop as int?,
      lastMessageAt: lastMessageAt == const $CopyWithPlaceholder()
          ? _value.lastMessageAt
          // ignore: cast_nullable_to_non_nullable
          : lastMessageAt as DateTime?,
      closedAt: closedAt == const $CopyWithPlaceholder()
          ? _value.closedAt
          // ignore: cast_nullable_to_non_nullable
          : closedAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $DirectMessageCopyWith on DirectMessage {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessage.copyWith(...)` or like so:`instanceOfDirectMessage.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageCWProxy get copyWith => _$DirectMessageCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessage _$DirectMessageFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'DirectMessage',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['id', 'initiator', 'recipient', 'status'],
        );
        final val = DirectMessage(
          id: $checkedConvert('id', (v) => v as String),
          accountId: $checkedConvert('account_id', (v) => v as String?),
          initiator: $checkedConvert(
            'initiator',
            (v) => AgentEndpoint.fromJson(v as Map<String, dynamic>),
          ),
          recipient: $checkedConvert(
            'recipient',
            (v) => AgentEndpoint.fromJson(v as Map<String, dynamic>),
          ),
          status: $checkedConvert(
            'status',
            (v) => $enumDecode(_$DirectMessageStatusEnumMap, v),
          ),
          crossAccount: $checkedConvert('cross_account', (v) => v as bool?),
          messageCount: $checkedConvert(
            'message_count',
            (v) => (v as num?)?.toInt(),
          ),
          hop: $checkedConvert('hop', (v) => (v as num?)?.toInt()),
          lastMessageAt: $checkedConvert(
            'last_message_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          closedAt: $checkedConvert(
            'closed_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'accountId': 'account_id',
        'crossAccount': 'cross_account',
        'messageCount': 'message_count',
        'lastMessageAt': 'last_message_at',
        'closedAt': 'closed_at',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$DirectMessageToJson(DirectMessage instance) =>
    <String, dynamic>{
      'id': instance.id,
      'account_id': ?instance.accountId,
      'initiator': instance.initiator.toJson(),
      'recipient': instance.recipient.toJson(),
      'status': _$DirectMessageStatusEnumMap[instance.status]!,
      'cross_account': ?instance.crossAccount,
      'message_count': ?instance.messageCount,
      'hop': ?instance.hop,
      'last_message_at': ?instance.lastMessageAt?.toIso8601String(),
      'closed_at': ?instance.closedAt?.toIso8601String(),
      'created_at': ?instance.createdAt?.toIso8601String(),
    };

const _$DirectMessageStatusEnumMap = {
  DirectMessageStatus.pending: 'pending',
  DirectMessageStatus.open: 'open',
  DirectMessageStatus.paused: 'paused',
  DirectMessageStatus.closed: 'closed',
  DirectMessageStatus.refused: 'refused',
};
