// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'test_model_profile_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TestModelProfileRequestCWProxy {
  TestModelProfileRequest profileId(String? profileId);

  TestModelProfileRequest profileText(String? profileText);

  TestModelProfileRequest fallbackModelRef(String? fallbackModelRef);

  TestModelProfileRequest botId(String? botId);

  TestModelProfileRequest samplePrompt(String samplePrompt);

  TestModelProfileRequest hints(PromptHints? hints);

  TestModelProfileRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TestModelProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TestModelProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  TestModelProfileRequest call({
    String? profileId,
    String? profileText,
    String? fallbackModelRef,
    String? botId,
    String samplePrompt,
    PromptHints? hints,
    List<SelectionCandidate>? localCandidates,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTestModelProfileRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTestModelProfileRequest.copyWith.fieldName(...)`
class _$TestModelProfileRequestCWProxyImpl
    implements _$TestModelProfileRequestCWProxy {
  const _$TestModelProfileRequestCWProxyImpl(this._value);

  final TestModelProfileRequest _value;

  @override
  TestModelProfileRequest profileId(String? profileId) =>
      this(profileId: profileId);

  @override
  TestModelProfileRequest profileText(String? profileText) =>
      this(profileText: profileText);

  @override
  TestModelProfileRequest fallbackModelRef(String? fallbackModelRef) =>
      this(fallbackModelRef: fallbackModelRef);

  @override
  TestModelProfileRequest botId(String? botId) => this(botId: botId);

  @override
  TestModelProfileRequest samplePrompt(String samplePrompt) =>
      this(samplePrompt: samplePrompt);

  @override
  TestModelProfileRequest hints(PromptHints? hints) => this(hints: hints);

  @override
  TestModelProfileRequest localCandidates(
    List<SelectionCandidate>? localCandidates,
  ) => this(localCandidates: localCandidates);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TestModelProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TestModelProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  TestModelProfileRequest call({
    Object? profileId = const $CopyWithPlaceholder(),
    Object? profileText = const $CopyWithPlaceholder(),
    Object? fallbackModelRef = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? samplePrompt = const $CopyWithPlaceholder(),
    Object? hints = const $CopyWithPlaceholder(),
    Object? localCandidates = const $CopyWithPlaceholder(),
  }) {
    return TestModelProfileRequest(
      profileId: profileId == const $CopyWithPlaceholder()
          ? _value.profileId
          // ignore: cast_nullable_to_non_nullable
          : profileId as String?,
      profileText: profileText == const $CopyWithPlaceholder()
          ? _value.profileText
          // ignore: cast_nullable_to_non_nullable
          : profileText as String?,
      fallbackModelRef: fallbackModelRef == const $CopyWithPlaceholder()
          ? _value.fallbackModelRef
          // ignore: cast_nullable_to_non_nullable
          : fallbackModelRef as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      samplePrompt: samplePrompt == const $CopyWithPlaceholder()
          ? _value.samplePrompt
          // ignore: cast_nullable_to_non_nullable
          : samplePrompt as String,
      hints: hints == const $CopyWithPlaceholder()
          ? _value.hints
          // ignore: cast_nullable_to_non_nullable
          : hints as PromptHints?,
      localCandidates: localCandidates == const $CopyWithPlaceholder()
          ? _value.localCandidates
          // ignore: cast_nullable_to_non_nullable
          : localCandidates as List<SelectionCandidate>?,
    );
  }
}

extension $TestModelProfileRequestCopyWith on TestModelProfileRequest {
  /// Returns a callable class that can be used as follows: `instanceOfTestModelProfileRequest.copyWith(...)` or like so:`instanceOfTestModelProfileRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TestModelProfileRequestCWProxy get copyWith =>
      _$TestModelProfileRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TestModelProfileRequest _$TestModelProfileRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TestModelProfileRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['sample_prompt']);
    final val = TestModelProfileRequest(
      profileId: $checkedConvert('profile_id', (v) => v as String?),
      profileText: $checkedConvert('profile_text', (v) => v as String?),
      fallbackModelRef: $checkedConvert(
        'fallback_model_ref',
        (v) => v as String?,
      ),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      samplePrompt: $checkedConvert('sample_prompt', (v) => v as String),
      hints: $checkedConvert(
        'hints',
        (v) =>
            v == null ? null : PromptHints.fromJson(v as Map<String, dynamic>),
      ),
      localCandidates: $checkedConvert(
        'local_candidates',
        (v) => (v as List<dynamic>?)
            ?.map((e) => SelectionCandidate.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'profileId': 'profile_id',
    'profileText': 'profile_text',
    'fallbackModelRef': 'fallback_model_ref',
    'botId': 'bot_id',
    'samplePrompt': 'sample_prompt',
    'localCandidates': 'local_candidates',
  },
);

Map<String, dynamic> _$TestModelProfileRequestToJson(
  TestModelProfileRequest instance,
) => <String, dynamic>{
  'profile_id': ?instance.profileId,
  'profile_text': ?instance.profileText,
  'fallback_model_ref': ?instance.fallbackModelRef,
  'bot_id': ?instance.botId,
  'sample_prompt': instance.samplePrompt,
  'hints': ?instance.hints?.toJson(),
  'local_candidates': ?instance.localCandidates
      ?.map((e) => e.toJson())
      .toList(),
};
