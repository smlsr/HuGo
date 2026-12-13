// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_send_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageSendRequestCWProxy {
  DirectMessageSendRequest fromAddress(String? fromAddress);

  DirectMessageSendRequest intent(DirectMessageIntent? intent);

  DirectMessageSendRequest text(String text);

  DirectMessageSendRequest data(Map<String, Object?>? data);

  DirectMessageSendRequest artifactRefs(List<ArtifactRef>? artifactRefs);

  DirectMessageSendRequest reply(DirectMessageReply? reply);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageSendRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageSendRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageSendRequest call({
    String? fromAddress,
    DirectMessageIntent? intent,
    String text,
    Map<String, Object?>? data,
    List<ArtifactRef>? artifactRefs,
    DirectMessageReply? reply,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageSendRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageSendRequest.copyWith.fieldName(...)`
class _$DirectMessageSendRequestCWProxyImpl
    implements _$DirectMessageSendRequestCWProxy {
  const _$DirectMessageSendRequestCWProxyImpl(this._value);

  final DirectMessageSendRequest _value;

  @override
  DirectMessageSendRequest fromAddress(String? fromAddress) =>
      this(fromAddress: fromAddress);

  @override
  DirectMessageSendRequest intent(DirectMessageIntent? intent) =>
      this(intent: intent);

  @override
  DirectMessageSendRequest text(String text) => this(text: text);

  @override
  DirectMessageSendRequest data(Map<String, Object?>? data) => this(data: data);

  @override
  DirectMessageSendRequest artifactRefs(List<ArtifactRef>? artifactRefs) =>
      this(artifactRefs: artifactRefs);

  @override
  DirectMessageSendRequest reply(DirectMessageReply? reply) =>
      this(reply: reply);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageSendRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageSendRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageSendRequest call({
    Object? fromAddress = const $CopyWithPlaceholder(),
    Object? intent = const $CopyWithPlaceholder(),
    Object? text = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
    Object? artifactRefs = const $CopyWithPlaceholder(),
    Object? reply = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageSendRequest(
      fromAddress: fromAddress == const $CopyWithPlaceholder()
          ? _value.fromAddress
          // ignore: cast_nullable_to_non_nullable
          : fromAddress as String?,
      intent: intent == const $CopyWithPlaceholder()
          ? _value.intent
          // ignore: cast_nullable_to_non_nullable
          : intent as DirectMessageIntent?,
      text: text == const $CopyWithPlaceholder()
          ? _value.text
          // ignore: cast_nullable_to_non_nullable
          : text as String,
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
    );
  }
}

extension $DirectMessageSendRequestCopyWith on DirectMessageSendRequest {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageSendRequest.copyWith(...)` or like so:`instanceOfDirectMessageSendRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageSendRequestCWProxy get copyWith =>
      _$DirectMessageSendRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageSendRequest _$DirectMessageSendRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DirectMessageSendRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['text']);
    final val = DirectMessageSendRequest(
      fromAddress: $checkedConvert('from_address', (v) => v as String?),
      intent: $checkedConvert(
        'intent',
        (v) => $enumDecodeNullable(_$DirectMessageIntentEnumMap, v),
      ),
      text: $checkedConvert('text', (v) => v as String),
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
    );
    return val;
  },
  fieldKeyMap: const {
    'fromAddress': 'from_address',
    'artifactRefs': 'artifact_refs',
  },
);

Map<String, dynamic> _$DirectMessageSendRequestToJson(
  DirectMessageSendRequest instance,
) => <String, dynamic>{
  'from_address': ?instance.fromAddress,
  'intent': ?_$DirectMessageIntentEnumMap[instance.intent],
  'text': instance.text,
  'data': ?instance.data,
  'artifact_refs': ?instance.artifactRefs?.map((e) => e.toJson()).toList(),
  'reply': ?_$DirectMessageReplyEnumMap[instance.reply],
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
