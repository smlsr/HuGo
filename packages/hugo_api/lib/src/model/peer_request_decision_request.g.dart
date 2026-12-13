// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'peer_request_decision_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PeerRequestDecisionRequestCWProxy {
  PeerRequestDecisionRequest decision(PeerRequestDecision decision);

  PeerRequestDecisionRequest note(String? note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerRequestDecisionRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerRequestDecisionRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerRequestDecisionRequest call({PeerRequestDecision decision, String? note});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPeerRequestDecisionRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPeerRequestDecisionRequest.copyWith.fieldName(...)`
class _$PeerRequestDecisionRequestCWProxyImpl
    implements _$PeerRequestDecisionRequestCWProxy {
  const _$PeerRequestDecisionRequestCWProxyImpl(this._value);

  final PeerRequestDecisionRequest _value;

  @override
  PeerRequestDecisionRequest decision(PeerRequestDecision decision) =>
      this(decision: decision);

  @override
  PeerRequestDecisionRequest note(String? note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerRequestDecisionRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerRequestDecisionRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerRequestDecisionRequest call({
    Object? decision = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
  }) {
    return PeerRequestDecisionRequest(
      decision: decision == const $CopyWithPlaceholder()
          ? _value.decision
          // ignore: cast_nullable_to_non_nullable
          : decision as PeerRequestDecision,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
    );
  }
}

extension $PeerRequestDecisionRequestCopyWith on PeerRequestDecisionRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPeerRequestDecisionRequest.copyWith(...)` or like so:`instanceOfPeerRequestDecisionRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PeerRequestDecisionRequestCWProxy get copyWith =>
      _$PeerRequestDecisionRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PeerRequestDecisionRequest _$PeerRequestDecisionRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PeerRequestDecisionRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['decision']);
  final val = PeerRequestDecisionRequest(
    decision: $checkedConvert(
      'decision',
      (v) => $enumDecode(_$PeerRequestDecisionEnumMap, v),
    ),
    note: $checkedConvert('note', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$PeerRequestDecisionRequestToJson(
  PeerRequestDecisionRequest instance,
) => <String, dynamic>{
  'decision': _$PeerRequestDecisionEnumMap[instance.decision]!,
  'note': ?instance.note,
};

const _$PeerRequestDecisionEnumMap = {
  PeerRequestDecision.allowOnce: 'allow_once',
  PeerRequestDecision.alwaysAllow: 'always_allow',
  PeerRequestDecision.deny: 'deny',
  PeerRequestDecision.block: 'block',
};
