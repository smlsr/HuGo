// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_override_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptOverrideCreateRequestCWProxy {
  PromptOverrideCreateRequest scopeKind(PromptScopeKind scopeKind);

  PromptOverrideCreateRequest scopeId(String scopeId);

  PromptOverrideCreateRequest slotId(String slotId);

  PromptOverrideCreateRequest mode(PromptMergeMode mode);

  PromptOverrideCreateRequest template(String template);

  PromptOverrideCreateRequest varsDefault(Map<String, Object?>? varsDefault);

  PromptOverrideCreateRequest note(String? note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideCreateRequest call({
    PromptScopeKind scopeKind,
    String scopeId,
    String slotId,
    PromptMergeMode mode,
    String template,
    Map<String, Object?>? varsDefault,
    String? note,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptOverrideCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptOverrideCreateRequest.copyWith.fieldName(...)`
class _$PromptOverrideCreateRequestCWProxyImpl
    implements _$PromptOverrideCreateRequestCWProxy {
  const _$PromptOverrideCreateRequestCWProxyImpl(this._value);

  final PromptOverrideCreateRequest _value;

  @override
  PromptOverrideCreateRequest scopeKind(PromptScopeKind scopeKind) =>
      this(scopeKind: scopeKind);

  @override
  PromptOverrideCreateRequest scopeId(String scopeId) => this(scopeId: scopeId);

  @override
  PromptOverrideCreateRequest slotId(String slotId) => this(slotId: slotId);

  @override
  PromptOverrideCreateRequest mode(PromptMergeMode mode) => this(mode: mode);

  @override
  PromptOverrideCreateRequest template(String template) =>
      this(template: template);

  @override
  PromptOverrideCreateRequest varsDefault(Map<String, Object?>? varsDefault) =>
      this(varsDefault: varsDefault);

  @override
  PromptOverrideCreateRequest note(String? note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideCreateRequest call({
    Object? scopeKind = const $CopyWithPlaceholder(),
    Object? scopeId = const $CopyWithPlaceholder(),
    Object? slotId = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? template = const $CopyWithPlaceholder(),
    Object? varsDefault = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
  }) {
    return PromptOverrideCreateRequest(
      scopeKind: scopeKind == const $CopyWithPlaceholder()
          ? _value.scopeKind
          // ignore: cast_nullable_to_non_nullable
          : scopeKind as PromptScopeKind,
      scopeId: scopeId == const $CopyWithPlaceholder()
          ? _value.scopeId
          // ignore: cast_nullable_to_non_nullable
          : scopeId as String,
      slotId: slotId == const $CopyWithPlaceholder()
          ? _value.slotId
          // ignore: cast_nullable_to_non_nullable
          : slotId as String,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as PromptMergeMode,
      template: template == const $CopyWithPlaceholder()
          ? _value.template
          // ignore: cast_nullable_to_non_nullable
          : template as String,
      varsDefault: varsDefault == const $CopyWithPlaceholder()
          ? _value.varsDefault
          // ignore: cast_nullable_to_non_nullable
          : varsDefault as Map<String, Object?>?,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
    );
  }
}

extension $PromptOverrideCreateRequestCopyWith on PromptOverrideCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPromptOverrideCreateRequest.copyWith(...)` or like so:`instanceOfPromptOverrideCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptOverrideCreateRequestCWProxy get copyWith =>
      _$PromptOverrideCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptOverrideCreateRequest _$PromptOverrideCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PromptOverrideCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'scope_kind',
        'scope_id',
        'slot_id',
        'mode',
        'template',
      ],
    );
    final val = PromptOverrideCreateRequest(
      scopeKind: $checkedConvert(
        'scope_kind',
        (v) => $enumDecode(_$PromptScopeKindEnumMap, v),
      ),
      scopeId: $checkedConvert('scope_id', (v) => v as String),
      slotId: $checkedConvert('slot_id', (v) => v as String),
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecode(_$PromptMergeModeEnumMap, v),
      ),
      template: $checkedConvert('template', (v) => v as String),
      varsDefault: $checkedConvert(
        'vars_default',
        (v) => v as Map<String, dynamic>?,
      ),
      note: $checkedConvert('note', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'scopeKind': 'scope_kind',
    'scopeId': 'scope_id',
    'slotId': 'slot_id',
    'varsDefault': 'vars_default',
  },
);

Map<String, dynamic> _$PromptOverrideCreateRequestToJson(
  PromptOverrideCreateRequest instance,
) => <String, dynamic>{
  'scope_kind': _$PromptScopeKindEnumMap[instance.scopeKind]!,
  'scope_id': instance.scopeId,
  'slot_id': instance.slotId,
  'mode': _$PromptMergeModeEnumMap[instance.mode]!,
  'template': instance.template,
  'vars_default': ?instance.varsDefault,
  'note': ?instance.note,
};

const _$PromptScopeKindEnumMap = {
  PromptScopeKind.platform: 'platform',
  PromptScopeKind.account: 'account',
  PromptScopeKind.bot: 'bot',
  PromptScopeKind.channel: 'channel',
  PromptScopeKind.board: 'board',
  PromptScopeKind.routine: 'routine',
  PromptScopeKind.task: 'task',
};

const _$PromptMergeModeEnumMap = {
  PromptMergeMode.replace: 'replace',
  PromptMergeMode.append: 'append',
  PromptMergeMode.prepend: 'prepend',
  PromptMergeMode.disable: 'disable',
};
