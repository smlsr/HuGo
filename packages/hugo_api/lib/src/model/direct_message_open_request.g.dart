// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_open_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageOpenRequestCWProxy {
  DirectMessageOpenRequest fromAddress(String fromAddress);

  DirectMessageOpenRequest toAddress(String toAddress);

  DirectMessageOpenRequest intent(DirectMessageIntent? intent);

  DirectMessageOpenRequest text(String text);

  DirectMessageOpenRequest data(Map<String, Object?>? data);

  DirectMessageOpenRequest artifactRefs(List<ArtifactRef>? artifactRefs);

  DirectMessageOpenRequest reply(DirectMessageReply? reply);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageOpenRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageOpenRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageOpenRequest call({
    String fromAddress,
    String toAddress,
    DirectMessageIntent? intent,
    String text,
    Map<String, Object?>? data,
    List<ArtifactRef>? artifactRefs,
    DirectMessageReply? reply,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageOpenRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageOpenRequest.copyWith.fieldName(...)`
class _$DirectMessageOpenRequestCWProxyImpl
    implements _$DirectMessageOpenRequestCWProxy {
  const _$DirectMessageOpenRequestCWProxyImpl(this._value);

  final DirectMessageOpenRequest _value;

  @override
  DirectMessageOpenRequest fromAddress(String fromAddress) =>
      this(fromAddress: fromAddress);

  @override
  DirectMessageOpenRequest toAddress(String toAddress) =>
      this(toAddress: toAddress);

  @override
  DirectMessageOpenRequest intent(DirectMessageIntent? intent) =>
      this(intent: intent);

  @override
  DirectMessageOpenRequest text(String text) => this(text: text);

  @override
  DirectMessageOpenRequest data(Map<String, Object?>? data) => this(data: data);

  @override
  DirectMessageOpenRequest artifactRefs(List<ArtifactRef>? artifactRefs) =>
      this(artifactRefs: artifactRefs);

  @override
  DirectMessageOpenRequest reply(DirectMessageReply? reply) =>
      this(reply: reply);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageOpenRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageOpenRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageOpenRequest call({
    Object? fromAddress = const $CopyWithPlaceholder(),
    Object? toAddress = const $CopyWithPlaceholder(),
    Object? intent = const $CopyWithPlaceholder(),
    Object? text = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
    Object? artifactRefs = const $CopyWithPlaceholder(),
    Object? reply = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageOpenRequest(
      fromAddress: fromAddress == const $CopyWithPlaceholder()
          ? _value.fromAddress
          // ignore: cast_nullable_to_non_nullable
          : fromAddress as String,
      toAddress: toAddress == const $CopyWithPlaceholder()
          ? _value.toAddress
          // ignore: cast_nullable_to_non_nullable
          : toAddress as String,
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

extension $DirectMessageOpenRequestCopyWith on DirectMessageOpenRequest {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageOpenRequest.copyWith(...)` or like so:`instanceOfDirectMessageOpenRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageOpenRequestCWProxy get copyWith =>
      _$DirectMessageOpenRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageOpenRequest _$DirectMessageOpenRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DirectMessageOpenRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['from_address', 'to_address', 'text'],
    );
    final val = DirectMessageOpenRequest(
      fromAddress: $checkedConvert('from_address', (v) => v as String),
      toAddress: $checkedConvert('to_address', (v) => v as String),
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
    'toAddress': 'to_address',
    'artifactRefs': 'artifact_refs',
  },
);

Map<String, dynamic> _$DirectMessageOpenRequestToJson(
  DirectMessageOpenRequest instance,
) => <String, dynamic>{
  'from_address': instance.fromAddress,
  'to_address': instance.toAddress,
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
