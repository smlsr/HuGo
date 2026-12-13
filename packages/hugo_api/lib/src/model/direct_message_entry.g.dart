// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageEntryCWProxy {
  DirectMessageEntry id(String id);

  DirectMessageEntry dmId(String dmId);

  DirectMessageEntry fromAddress(String fromAddress);

  DirectMessageEntry intent(DirectMessageIntent? intent);

  DirectMessageEntry text(String? text);

  DirectMessageEntry data(Map<String, Object?>? data);

  DirectMessageEntry artifactRefs(List<ArtifactRef>? artifactRefs);

  DirectMessageEntry reply(DirectMessageReply? reply);

  DirectMessageEntry hop(int? hop);

  DirectMessageEntry tainted(bool? tainted);

  DirectMessageEntry delivery(PeerDelivery delivery);

  DirectMessageEntry createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageEntry call({
    String id,
    String dmId,
    String fromAddress,
    DirectMessageIntent? intent,
    String? text,
    Map<String, Object?>? data,
    List<ArtifactRef>? artifactRefs,
    DirectMessageReply? reply,
    int? hop,
    bool? tainted,
    PeerDelivery delivery,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageEntry.copyWith.fieldName(...)`
class _$DirectMessageEntryCWProxyImpl implements _$DirectMessageEntryCWProxy {
  const _$DirectMessageEntryCWProxyImpl(this._value);

  final DirectMessageEntry _value;

  @override
  DirectMessageEntry id(String id) => this(id: id);

  @override
  DirectMessageEntry dmId(String dmId) => this(dmId: dmId);

  @override
  DirectMessageEntry fromAddress(String fromAddress) =>
      this(fromAddress: fromAddress);

  @override
  DirectMessageEntry intent(DirectMessageIntent? intent) =>
      this(intent: intent);

  @override
  DirectMessageEntry text(String? text) => this(text: text);

  @override
  DirectMessageEntry data(Map<String, Object?>? data) => this(data: data);

  @override
  DirectMessageEntry artifactRefs(List<ArtifactRef>? artifactRefs) =>
      this(artifactRefs: artifactRefs);

  @override
  DirectMessageEntry reply(DirectMessageReply? reply) => this(reply: reply);

  @override
  DirectMessageEntry hop(int? hop) => this(hop: hop);

  @override
  DirectMessageEntry tainted(bool? tainted) => this(tainted: tainted);

  @override
  DirectMessageEntry delivery(PeerDelivery delivery) =>
      this(delivery: delivery);

  @override
  DirectMessageEntry createdAt(DateTime? createdAt) =>
      this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageEntry call({
    Object? id = const $CopyWithPlaceholder(),
    Object? dmId = const $CopyWithPlaceholder(),
    Object? fromAddress = const $CopyWithPlaceholder(),
    Object? intent = const $CopyWithPlaceholder(),
    Object? text = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
    Object? artifactRefs = const $CopyWithPlaceholder(),
    Object? reply = const $CopyWithPlaceholder(),
    Object? hop = const $CopyWithPlaceholder(),
    Object? tainted = const $CopyWithPlaceholder(),
    Object? delivery = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageEntry(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      dmId: dmId == const $CopyWithPlaceholder()
          ? _value.dmId
          // ignore: cast_nullable_to_non_nullable
          : dmId as String,
      fromAddress: fromAddress == const $CopyWithPlaceholder()
          ? _value.fromAddress
          // ignore: cast_nullable_to_non_nullable
          : fromAddress as String,
      intent: intent == const $CopyWithPlaceholder()
          ? _value.intent
          // ignore: cast_nullable_to_non_nullable
          : intent as DirectMessageIntent?,
      text: text == const $CopyWithPlaceholder()
          ? _value.text
          // ignore: cast_nullable_to_non_nullable
          : text as String?,
      data: data == const $CopyWithPlaceholder()
          ? _value.data
          // ignore: cast_nullable_to_non_nullable
          : data as Map<String, Object?>?,
      artifactRefs: artifactRefs == const $CopyWithPlaceholder()
          ? _value.artifactRefs
          // ignore: cast_nullable_to_non_nullable
          : artifactRefs as List<ArtifactRef>?,
      reply: reply == const $CopyWithPlaceholder()
          ? _value.reply
          // ignore: cast_nullable_to_non_nullable
          : reply as DirectMessageReply?,
      hop: hop == const $CopyWithPlaceholder()
          ? _value.hop
          // ignore: cast_nullable_to_non_nullable
          : hop as int?,
      tainted: tainted == const $CopyWithPlaceholder()
          ? _value.tainted
          // ignore: cast_nullable_to_non_nullable
          : tainted as bool?,
      delivery: delivery == const $CopyWithPlaceholder()
          ? _value.delivery
          // ignore: cast_nullable_to_non_nullable
          : delivery as PeerDelivery,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $DirectMessageEntryCopyWith on DirectMessageEntry {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageEntry.copyWith(...)` or like so:`instanceOfDirectMessageEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageEntryCWProxy get copyWith =>
      _$DirectMessageEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageEntry _$DirectMessageEntryFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'DirectMessageEntry',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['id', 'dm_id', 'from_address', 'delivery'],
        );
        final val = DirectMessageEntry(
          id: $checkedConvert('id', (v) => v as String),
          dmId: $checkedConvert('dm_id', (v) => v as String),
          fromAddress: $checkedConvert('from_address', (v) => v as String),
          intent: $checkedConvert(
            'intent',
            (v) => $enumDecodeNullable(_$DirectMessageIntentEnumMap, v),
          ),
          text: $checkedConvert('text', (v) => v as String?),
          data: $checkedConvert('data', (v) => v as Map<String, dynamic>?),
          artifactRefs: $checkedConvert(
            'artifact_refs',
            (v) => (v as List<dynamic>?)
                ?.map((e) => ArtifactRef.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          reply: $checkedConvert(
            'reply',
            (v) => $enumDecodeNullable(_$DirectMessageReplyEnumMap, v),
          ),
          hop: $checkedConvert('hop', (v) => (v as num?)?.toInt()),
          tainted: $checkedConvert('tainted', (v) => v as bool?),
          delivery: $checkedConvert(
            'delivery',
            (v) => $enumDecode(_$PeerDeliveryEnumMap, v),
          ),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'dmId': 'dm_id',
        'fromAddress': 'from_address',
        'artifactRefs': 'artifact_refs',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$DirectMessageEntryToJson(DirectMessageEntry instance) =>
    <String, dynamic>{
      'id': instance.id,
      'dm_id': instance.dmId,
      'from_address': instance.fromAddress,
      'intent': ?_$DirectMessageIntentEnumMap[instance.intent],
      'text': ?instance.text,
      'data': ?instance.data,
      'artifact_refs': ?instance.artifactRefs?.map((e) => e.toJson()).toList(),
      'reply': ?_$DirectMessageReplyEnumMap[instance.reply],
      'hop': ?instance.hop,
      'tainted': ?instance.tainted,
      'delivery': _$PeerDeliveryEnumMap[instance.delivery]!,
      'created_at': ?instance.createdAt?.toIso8601String(),
    };

const _$DirectMessageIntentEnumMap = {
  DirectMessageIntent.request: 'request',
  DirectMessageIntent.question: 'question',
  DirectMessageIntent.result: 'result',
  DirectMessageIntent.status: 'status',
  DirectMessageIntent.fyi: 'fyi',
};

const _$DirectMessageReplyEnumMap = {
  DirectMessageReply.resume: 'resume',
  DirectMessageReply.poll: 'poll',
  DirectMessageReply.none: 'none',
};

const _$PeerDeliveryEnumMap = {
  PeerDelivery.delivered: 'delivered',
  PeerDelivery.pendingApproval: 'pending_approval',
  PeerDelivery.refused: 'refused',
};
