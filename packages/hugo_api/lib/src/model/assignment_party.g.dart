// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'assignment_party.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AssignmentPartyCWProxy {
  AssignmentParty kind(AssignmentPartyKindEnum kind);

  AssignmentParty id(String id);

  AssignmentParty botId(String? botId);

  AssignmentParty conversationId(String? conversationId);

  AssignmentParty runId(String? runId);

  AssignmentParty waitId(String? waitId);

  AssignmentParty delegatedByUser(String? delegatedByUser);

  AssignmentParty approvalMode(AssignmentPartyApprovalModeEnum? approvalMode);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AssignmentParty(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AssignmentParty(...).copyWith(id: 12, name: "My name")
  /// ````
  AssignmentParty call({
    AssignmentPartyKindEnum kind,
    String id,
    String? botId,
    String? conversationId,
    String? runId,
    String? waitId,
    String? delegatedByUser,
    AssignmentPartyApprovalModeEnum? approvalMode,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAssignmentParty.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAssignmentParty.copyWith.fieldName(...)`
class _$AssignmentPartyCWProxyImpl implements _$AssignmentPartyCWProxy {
  const _$AssignmentPartyCWProxyImpl(this._value);

  final AssignmentParty _value;

  @override
  AssignmentParty kind(AssignmentPartyKindEnum kind) => this(kind: kind);

  @override
  AssignmentParty id(String id) => this(id: id);

  @override
  AssignmentParty botId(String? botId) => this(botId: botId);

  @override
  AssignmentParty conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  AssignmentParty runId(String? runId) => this(runId: runId);

  @override
  AssignmentParty waitId(String? waitId) => this(waitId: waitId);

  @override
  AssignmentParty delegatedByUser(String? delegatedByUser) =>
      this(delegatedByUser: delegatedByUser);

  @override
  AssignmentParty approvalMode(AssignmentPartyApprovalModeEnum? approvalMode) =>
      this(approvalMode: approvalMode);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AssignmentParty(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AssignmentParty(...).copyWith(id: 12, name: "My name")
  /// ````
  AssignmentParty call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? waitId = const $CopyWithPlaceholder(),
    Object? delegatedByUser = const $CopyWithPlaceholder(),
    Object? approvalMode = const $CopyWithPlaceholder(),
  }) {
    return AssignmentParty(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as AssignmentPartyKindEnum,
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      waitId: waitId == const $CopyWithPlaceholder()
          ? _value.waitId
          // ignore: cast_nullable_to_non_nullable
          : waitId as String?,
      delegatedByUser: delegatedByUser == const $CopyWithPlaceholder()
          ? _value.delegatedByUser
          // ignore: cast_nullable_to_non_nullable
          : delegatedByUser as String?,
      approvalMode: approvalMode == const $CopyWithPlaceholder()
          ? _value.approvalMode
          // ignore: cast_nullable_to_non_nullable
          : approvalMode as AssignmentPartyApprovalModeEnum?,
    );
  }
}

extension $AssignmentPartyCopyWith on AssignmentParty {
  /// Returns a callable class that can be used as follows: `instanceOfAssignmentParty.copyWith(...)` or like so:`instanceOfAssignmentParty.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AssignmentPartyCWProxy get copyWith => _$AssignmentPartyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AssignmentParty _$AssignmentPartyFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AssignmentParty',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['kind', 'id']);
    final val = AssignmentParty(
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$AssignmentPartyKindEnumEnumMap, v),
      ),
      id: $checkedConvert('id', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      waitId: $checkedConvert('wait_id', (v) => v as String?),
      delegatedByUser: $checkedConvert(
        'delegated_by_user',
        (v) => v as String?,
      ),
      approvalMode: $checkedConvert(
        'approval_mode',
        (v) => $enumDecodeNullable(_$AssignmentPartyApprovalModeEnumEnumMap, v),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
    'runId': 'run_id',
    'waitId': 'wait_id',
    'delegatedByUser': 'delegated_by_user',
    'approvalMode': 'approval_mode',
  },
);

Map<String, dynamic> _$AssignmentPartyToJson(AssignmentParty instance) =>
    <String, dynamic>{
      'kind': _$AssignmentPartyKindEnumEnumMap[instance.kind]!,
      'id': instance.id,
      'bot_id': ?instance.botId,
      'conversation_id': ?instance.conversationId,
      'run_id': ?instance.runId,
      'wait_id': ?instance.waitId,
      'delegated_by_user': ?instance.delegatedByUser,
      'approval_mode':
          ?_$AssignmentPartyApprovalModeEnumEnumMap[instance.approvalMode],
    };

const _$AssignmentPartyKindEnumEnumMap = {
  AssignmentPartyKindEnum.bot: 'bot',
  AssignmentPartyKindEnum.person: 'person',
  AssignmentPartyKindEnum.routine: 'routine',
};

const _$AssignmentPartyApprovalModeEnumEnumMap = {
  AssignmentPartyApprovalModeEnum.ask: 'ask',
  AssignmentPartyApprovalModeEnum.auto: 'auto',
  AssignmentPartyApprovalModeEnum.full: 'full',
};
