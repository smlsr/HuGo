// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'peer_grant.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PeerGrantCWProxy {
  PeerGrant id(String id);

  PeerGrant targetBotId(String targetBotId);

  PeerGrant peerAddress(String peerAddress);

  PeerGrant peerKind(PeerGrantPeerKindEnum? peerKind);

  PeerGrant peerId(String? peerId);

  PeerGrant peerAccountId(String? peerAccountId);

  PeerGrant status(PeerGrantStatus status);

  PeerGrant scope(PeerGrantScopeEnum scope);

  PeerGrant dmId(String? dmId);

  PeerGrant decidedBy(String? decidedBy);

  PeerGrant decidedAt(DateTime? decidedAt);

  PeerGrant createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerGrant(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerGrant(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerGrant call({
    String id,
    String targetBotId,
    String peerAddress,
    PeerGrantPeerKindEnum? peerKind,
    String? peerId,
    String? peerAccountId,
    PeerGrantStatus status,
    PeerGrantScopeEnum scope,
    String? dmId,
    String? decidedBy,
    DateTime? decidedAt,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPeerGrant.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPeerGrant.copyWith.fieldName(...)`
class _$PeerGrantCWProxyImpl implements _$PeerGrantCWProxy {
  const _$PeerGrantCWProxyImpl(this._value);

  final PeerGrant _value;

  @override
  PeerGrant id(String id) => this(id: id);

  @override
  PeerGrant targetBotId(String targetBotId) => this(targetBotId: targetBotId);

  @override
  PeerGrant peerAddress(String peerAddress) => this(peerAddress: peerAddress);

  @override
  PeerGrant peerKind(PeerGrantPeerKindEnum? peerKind) =>
      this(peerKind: peerKind);

  @override
  PeerGrant peerId(String? peerId) => this(peerId: peerId);

  @override
  PeerGrant peerAccountId(String? peerAccountId) =>
      this(peerAccountId: peerAccountId);

  @override
  PeerGrant status(PeerGrantStatus status) => this(status: status);

  @override
  PeerGrant scope(PeerGrantScopeEnum scope) => this(scope: scope);

  @override
  PeerGrant dmId(String? dmId) => this(dmId: dmId);

  @override
  PeerGrant decidedBy(String? decidedBy) => this(decidedBy: decidedBy);

  @override
  PeerGrant decidedAt(DateTime? decidedAt) => this(decidedAt: decidedAt);

  @override
  PeerGrant createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerGrant(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerGrant(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerGrant call({
    Object? id = const $CopyWithPlaceholder(),
    Object? targetBotId = const $CopyWithPlaceholder(),
    Object? peerAddress = const $CopyWithPlaceholder(),
    Object? peerKind = const $CopyWithPlaceholder(),
    Object? peerId = const $CopyWithPlaceholder(),
    Object? peerAccountId = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? dmId = const $CopyWithPlaceholder(),
    Object? decidedBy = const $CopyWithPlaceholder(),
    Object? decidedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return PeerGrant(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      targetBotId: targetBotId == const $CopyWithPlaceholder()
          ? _value.targetBotId
          // ignore: cast_nullable_to_non_nullable
          : targetBotId as String,
      peerAddress: peerAddress == const $CopyWithPlaceholder()
          ? _value.peerAddress
          // ignore: cast_nullable_to_non_nullable
          : peerAddress as String,
      peerKind: peerKind == const $CopyWithPlaceholder()
          ? _value.peerKind
          // ignore: cast_nullable_to_non_nullable
          : peerKind as PeerGrantPeerKindEnum?,
      peerId: peerId == const $CopyWithPlaceholder()
          ? _value.peerId
          // ignore: cast_nullable_to_non_nullable
          : peerId as String?,
      peerAccountId: peerAccountId == const $CopyWithPlaceholder()
          ? _value.peerAccountId
          // ignore: cast_nullable_to_non_nullable
          : peerAccountId as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PeerGrantStatus,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as PeerGrantScopeEnum,
      dmId: dmId == const $CopyWithPlaceholder()
          ? _value.dmId
          // ignore: cast_nullable_to_non_nullable
          : dmId as String?,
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
    );
  }
}

extension $PeerGrantCopyWith on PeerGrant {
  /// Returns a callable class that can be used as follows: `instanceOfPeerGrant.copyWith(...)` or like so:`instanceOfPeerGrant.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PeerGrantCWProxy get copyWith => _$PeerGrantCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PeerGrant _$PeerGrantFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PeerGrant',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'target_bot_id',
        'peer_address',
        'status',
        'scope',
      ],
    );
    final val = PeerGrant(
      id: $checkedConvert('id', (v) => v as String),
      targetBotId: $checkedConvert('target_bot_id', (v) => v as String),
      peerAddress: $checkedConvert('peer_address', (v) => v as String),
      peerKind: $checkedConvert(
        'peer_kind',
        (v) => $enumDecodeNullable(_$PeerGrantPeerKindEnumEnumMap, v),
      ),
      peerId: $checkedConvert('peer_id', (v) => v as String?),
      peerAccountId: $checkedConvert('peer_account_id', (v) => v as String?),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$PeerGrantStatusEnumMap, v),
      ),
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecode(_$PeerGrantScopeEnumEnumMap, v),
      ),
      dmId: $checkedConvert('dm_id', (v) => v as String?),
      decidedBy: $checkedConvert('decided_by', (v) => v as String?),
      decidedAt: $checkedConvert(
        'decided_at',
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
    'targetBotId': 'target_bot_id',
    'peerAddress': 'peer_address',
    'peerKind': 'peer_kind',
    'peerId': 'peer_id',
    'peerAccountId': 'peer_account_id',
    'dmId': 'dm_id',
    'decidedBy': 'decided_by',
    'decidedAt': 'decided_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$PeerGrantToJson(PeerGrant instance) => <String, dynamic>{
  'id': instance.id,
  'target_bot_id': instance.targetBotId,
  'peer_address': instance.peerAddress,
  'peer_kind': ?_$PeerGrantPeerKindEnumEnumMap[instance.peerKind],
  'peer_id': ?instance.peerId,
  'peer_account_id': ?instance.peerAccountId,
  'status': _$PeerGrantStatusEnumMap[instance.status]!,
  'scope': _$PeerGrantScopeEnumEnumMap[instance.scope]!,
  'dm_id': ?instance.dmId,
  'decided_by': ?instance.decidedBy,
  'decided_at': ?instance.decidedAt?.toIso8601String(),
  'created_at': ?instance.createdAt?.toIso8601String(),
};

const _$PeerGrantPeerKindEnumEnumMap = {
  PeerGrantPeerKindEnum.bot: 'bot',
  PeerGrantPeerKindEnum.task: 'task',
};

const _$PeerGrantStatusEnumMap = {
  PeerGrantStatus.approved: 'approved',
  PeerGrantStatus.blocked: 'blocked',
  PeerGrantStatus.revoked: 'revoked',
};

const _$PeerGrantScopeEnumEnumMap = {
  PeerGrantScopeEnum.always: 'always',
  PeerGrantScopeEnum.conversation: 'conversation',
};
