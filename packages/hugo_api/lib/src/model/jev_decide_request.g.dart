// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'jev_decide_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$JevDecideRequestCWProxy {
  JevDecideRequest selectionMode(JevSelectionMode selectionMode);

  JevDecideRequest prompt(String? prompt);

  JevDecideRequest directModelRef(String? directModelRef);

  JevDecideRequest profileId(String? profileId);

  JevDecideRequest profileSlug(String? profileSlug);

  JevDecideRequest botId(String? botId);

  JevDecideRequest runId(String? runId);

  JevDecideRequest conversationId(String? conversationId);

  JevDecideRequest idempotencyKey(String? idempotencyKey);

  JevDecideRequest dryRun(bool? dryRun);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevDecideRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevDecideRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  JevDecideRequest call({
    JevSelectionMode selectionMode,
    String? prompt,
    String? directModelRef,
    String? profileId,
    String? profileSlug,
    String? botId,
    String? runId,
    String? conversationId,
    String? idempotencyKey,
    bool? dryRun,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfJevDecideRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfJevDecideRequest.copyWith.fieldName(...)`
class _$JevDecideRequestCWProxyImpl implements _$JevDecideRequestCWProxy {
  const _$JevDecideRequestCWProxyImpl(this._value);

  final JevDecideRequest _value;

  @override
  JevDecideRequest selectionMode(JevSelectionMode selectionMode) =>
      this(selectionMode: selectionMode);

  @override
  JevDecideRequest prompt(String? prompt) => this(prompt: prompt);

  @override
  JevDecideRequest directModelRef(String? directModelRef) =>
      this(directModelRef: directModelRef);

  @override
  JevDecideRequest profileId(String? profileId) => this(profileId: profileId);

  @override
  JevDecideRequest profileSlug(String? profileSlug) =>
      this(profileSlug: profileSlug);

  @override
  JevDecideRequest botId(String? botId) => this(botId: botId);

  @override
  JevDecideRequest runId(String? runId) => this(runId: runId);

  @override
  JevDecideRequest conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  JevDecideRequest idempotencyKey(String? idempotencyKey) =>
      this(idempotencyKey: idempotencyKey);

  @override
  JevDecideRequest dryRun(bool? dryRun) => this(dryRun: dryRun);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevDecideRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevDecideRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  JevDecideRequest call({
    Object? selectionMode = const $CopyWithPlaceholder(),
    Object? prompt = const $CopyWithPlaceholder(),
    Object? directModelRef = const $CopyWithPlaceholder(),
    Object? profileId = const $CopyWithPlaceholder(),
    Object? profileSlug = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? idempotencyKey = const $CopyWithPlaceholder(),
    Object? dryRun = const $CopyWithPlaceholder(),
  }) {
    return JevDecideRequest(
      selectionMode: selectionMode == const $CopyWithPlaceholder()
          ? _value.selectionMode
          // ignore: cast_nullable_to_non_nullable
          : selectionMode as JevSelectionMode,
      prompt: prompt == const $CopyWithPlaceholder()
          ? _value.prompt
          // ignore: cast_nullable_to_non_nullable
          : prompt as String?,
      directModelRef: directModelRef == const $CopyWithPlaceholder()
          ? _value.directModelRef
          // ignore: cast_nullable_to_non_nullable
          : directModelRef as String?,
      profileId: profileId == const $CopyWithPlaceholder()
          ? _value.profileId
          // ignore: cast_nullable_to_non_nullable
          : profileId as String?,
      profileSlug: profileSlug == const $CopyWithPlaceholder()
          ? _value.profileSlug
          // ignore: cast_nullable_to_non_nullable
          : profileSlug as String?,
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
      idempotencyKey: idempotencyKey == const $CopyWithPlaceholder()
          ? _value.idempotencyKey
          // ignore: cast_nullable_to_non_nullable
          : idempotencyKey as String?,
      dryRun: dryRun == const $CopyWithPlaceholder()
          ? _value.dryRun
          // ignore: cast_nullable_to_non_nullable
          : dryRun as bool?,
    );
  }
}

extension $JevDecideRequestCopyWith on JevDecideRequest {
  /// Returns a callable class that can be used as follows: `instanceOfJevDecideRequest.copyWith(...)` or like so:`instanceOfJevDecideRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$JevDecideRequestCWProxy get copyWith => _$JevDecideRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

JevDecideRequest _$JevDecideRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'JevDecideRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['selection_mode']);
    final val = JevDecideRequest(
      selectionMode: $checkedConvert(
        'selection_mode',
        (v) => $enumDecode(_$JevSelectionModeEnumMap, v),
      ),
      prompt: $checkedConvert('prompt', (v) => v as String?),
      directModelRef: $checkedConvert('direct_model_ref', (v) => v as String?),
      profileId: $checkedConvert('profile_id', (v) => v as String?),
      profileSlug: $checkedConvert('profile_slug', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      idempotencyKey: $checkedConvert('idempotency_key', (v) => v as String?),
      dryRun: $checkedConvert('dry_run', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'selectionMode': 'selection_mode',
    'directModelRef': 'direct_model_ref',
    'profileId': 'profile_id',
    'profileSlug': 'profile_slug',
    'botId': 'bot_id',
    'runId': 'run_id',
    'conversationId': 'conversation_id',
    'idempotencyKey': 'idempotency_key',
    'dryRun': 'dry_run',
  },
);

Map<String, dynamic> _$JevDecideRequestToJson(JevDecideRequest instance) =>
    <String, dynamic>{
      'selection_mode': _$JevSelectionModeEnumMap[instance.selectionMode]!,
      'prompt': ?instance.prompt,
      'direct_model_ref': ?instance.directModelRef,
      'profile_id': ?instance.profileId,
      'profile_slug': ?instance.profileSlug,
      'bot_id': ?instance.botId,
      'run_id': ?instance.runId,
      'conversation_id': ?instance.conversationId,
      'idempotency_key': ?instance.idempotencyKey,
      'dry_run': ?instance.dryRun,
    };

const _$JevSelectionModeEnumMap = {
  JevSelectionMode.JevSelectionModeDirect: 'direct',
  JevSelectionMode.JevSelectionModeAuto: 'auto',
  JevSelectionMode.JevSelectionModeProfile: 'profile',
};
