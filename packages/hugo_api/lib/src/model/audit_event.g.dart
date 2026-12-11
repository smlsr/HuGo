// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'audit_event.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AuditEventCWProxy {
  AuditEvent id(String? id);

  AuditEvent at(DateTime? at);

  AuditEvent actor(String? actor);

  AuditEvent botId(String? botId);

  AuditEvent runId(String? runId);

  AuditEvent action(String? action);

  AuditEvent kind(String? kind);

  AuditEvent target(String? target);

  AuditEvent ruleId(String? ruleId);

  AuditEvent outcome(String? outcome);

  AuditEvent hashPrev(String? hashPrev);

  AuditEvent hash(String? hash);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AuditEvent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AuditEvent(...).copyWith(id: 12, name: "My name")
  /// ````
  AuditEvent call({
    String? id,
    DateTime? at,
    String? actor,
    String? botId,
    String? runId,
    String? action,
    String? kind,
    String? target,
    String? ruleId,
    String? outcome,
    String? hashPrev,
    String? hash,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAuditEvent.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAuditEvent.copyWith.fieldName(...)`
class _$AuditEventCWProxyImpl implements _$AuditEventCWProxy {
  const _$AuditEventCWProxyImpl(this._value);

  final AuditEvent _value;

  @override
  AuditEvent id(String? id) => this(id: id);

  @override
  AuditEvent at(DateTime? at) => this(at: at);

  @override
  AuditEvent actor(String? actor) => this(actor: actor);

  @override
  AuditEvent botId(String? botId) => this(botId: botId);

  @override
  AuditEvent runId(String? runId) => this(runId: runId);

  @override
  AuditEvent action(String? action) => this(action: action);

  @override
  AuditEvent kind(String? kind) => this(kind: kind);

  @override
  AuditEvent target(String? target) => this(target: target);

  @override
  AuditEvent ruleId(String? ruleId) => this(ruleId: ruleId);

  @override
  AuditEvent outcome(String? outcome) => this(outcome: outcome);

  @override
  AuditEvent hashPrev(String? hashPrev) => this(hashPrev: hashPrev);

  @override
  AuditEvent hash(String? hash) => this(hash: hash);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AuditEvent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AuditEvent(...).copyWith(id: 12, name: "My name")
  /// ````
  AuditEvent call({
    Object? id = const $CopyWithPlaceholder(),
    Object? at = const $CopyWithPlaceholder(),
    Object? actor = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? action = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? target = const $CopyWithPlaceholder(),
    Object? ruleId = const $CopyWithPlaceholder(),
    Object? outcome = const $CopyWithPlaceholder(),
    Object? hashPrev = const $CopyWithPlaceholder(),
    Object? hash = const $CopyWithPlaceholder(),
  }) {
    return AuditEvent(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      at: at == const $CopyWithPlaceholder()
          ? _value.at
          // ignore: cast_nullable_to_non_nullable
          : at as DateTime?,
      actor: actor == const $CopyWithPlaceholder()
          ? _value.actor
          // ignore: cast_nullable_to_non_nullable
          : actor as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      action: action == const $CopyWithPlaceholder()
          ? _value.action
          // ignore: cast_nullable_to_non_nullable
          : action as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String?,
      target: target == const $CopyWithPlaceholder()
          ? _value.target
          // ignore: cast_nullable_to_non_nullable
          : target as String?,
      ruleId: ruleId == const $CopyWithPlaceholder()
          ? _value.ruleId
          // ignore: cast_nullable_to_non_nullable
          : ruleId as String?,
      outcome: outcome == const $CopyWithPlaceholder()
          ? _value.outcome
          // ignore: cast_nullable_to_non_nullable
          : outcome as String?,
      hashPrev: hashPrev == const $CopyWithPlaceholder()
          ? _value.hashPrev
          // ignore: cast_nullable_to_non_nullable
          : hashPrev as String?,
      hash: hash == const $CopyWithPlaceholder()
          ? _value.hash
          // ignore: cast_nullable_to_non_nullable
          : hash as String?,
    );
  }
}

extension $AuditEventCopyWith on AuditEvent {
  /// Returns a callable class that can be used as follows: `instanceOfAuditEvent.copyWith(...)` or like so:`instanceOfAuditEvent.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AuditEventCWProxy get copyWith => _$AuditEventCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AuditEvent _$AuditEventFromJson(Map<String, dynamic> json) => $checkedCreate(
  'AuditEvent',
  json,
  ($checkedConvert) {
    final val = AuditEvent(
      id: $checkedConvert('id', (v) => v as String?),
      at: $checkedConvert(
        'at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      actor: $checkedConvert('actor', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      action: $checkedConvert('action', (v) => v as String?),
      kind: $checkedConvert('kind', (v) => v as String?),
      target: $checkedConvert('target', (v) => v as String?),
      ruleId: $checkedConvert('rule_id', (v) => v as String?),
      outcome: $checkedConvert('outcome', (v) => v as String?),
      hashPrev: $checkedConvert('hash_prev', (v) => v as String?),
      hash: $checkedConvert('hash', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'runId': 'run_id',
    'ruleId': 'rule_id',
    'hashPrev': 'hash_prev',
  },
);

Map<String, dynamic> _$AuditEventToJson(AuditEvent instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'at': ?instance.at?.toIso8601String(),
      'actor': ?instance.actor,
      'bot_id': ?instance.botId,
      'run_id': ?instance.runId,
      'action': ?instance.action,
      'kind': ?instance.kind,
      'target': ?instance.target,
      'rule_id': ?instance.ruleId,
      'outcome': ?instance.outcome,
      'hash_prev': ?instance.hashPrev,
      'hash': ?instance.hash,
    };
