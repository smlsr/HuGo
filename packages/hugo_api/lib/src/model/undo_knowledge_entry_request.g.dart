// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'undo_knowledge_entry_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UndoKnowledgeEntryRequestCWProxy {
  UndoKnowledgeEntryRequest targetRev(int? targetRev);

  UndoKnowledgeEntryRequest revisionId(String? revisionId);

  UndoKnowledgeEntryRequest expectedRev(int? expectedRev);

  UndoKnowledgeEntryRequest archiveOnRev1(bool? archiveOnRev1);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UndoKnowledgeEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UndoKnowledgeEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UndoKnowledgeEntryRequest call({
    int? targetRev,
    String? revisionId,
    int? expectedRev,
    bool? archiveOnRev1,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUndoKnowledgeEntryRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUndoKnowledgeEntryRequest.copyWith.fieldName(...)`
class _$UndoKnowledgeEntryRequestCWProxyImpl
    implements _$UndoKnowledgeEntryRequestCWProxy {
  const _$UndoKnowledgeEntryRequestCWProxyImpl(this._value);

  final UndoKnowledgeEntryRequest _value;

  @override
  UndoKnowledgeEntryRequest targetRev(int? targetRev) =>
      this(targetRev: targetRev);

  @override
  UndoKnowledgeEntryRequest revisionId(String? revisionId) =>
      this(revisionId: revisionId);

  @override
  UndoKnowledgeEntryRequest expectedRev(int? expectedRev) =>
      this(expectedRev: expectedRev);

  @override
  UndoKnowledgeEntryRequest archiveOnRev1(bool? archiveOnRev1) =>
      this(archiveOnRev1: archiveOnRev1);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UndoKnowledgeEntryRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UndoKnowledgeEntryRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UndoKnowledgeEntryRequest call({
    Object? targetRev = const $CopyWithPlaceholder(),
    Object? revisionId = const $CopyWithPlaceholder(),
    Object? expectedRev = const $CopyWithPlaceholder(),
    Object? archiveOnRev1 = const $CopyWithPlaceholder(),
  }) {
    return UndoKnowledgeEntryRequest(
      targetRev: targetRev == const $CopyWithPlaceholder()
          ? _value.targetRev
          // ignore: cast_nullable_to_non_nullable
          : targetRev as int?,
      revisionId: revisionId == const $CopyWithPlaceholder()
          ? _value.revisionId
          // ignore: cast_nullable_to_non_nullable
          : revisionId as String?,
      expectedRev: expectedRev == const $CopyWithPlaceholder()
          ? _value.expectedRev
          // ignore: cast_nullable_to_non_nullable
          : expectedRev as int?,
      archiveOnRev1: archiveOnRev1 == const $CopyWithPlaceholder()
          ? _value.archiveOnRev1
          // ignore: cast_nullable_to_non_nullable
          : archiveOnRev1 as bool?,
    );
  }
}

extension $UndoKnowledgeEntryRequestCopyWith on UndoKnowledgeEntryRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUndoKnowledgeEntryRequest.copyWith(...)` or like so:`instanceOfUndoKnowledgeEntryRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UndoKnowledgeEntryRequestCWProxy get copyWith =>
      _$UndoKnowledgeEntryRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UndoKnowledgeEntryRequest _$UndoKnowledgeEntryRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UndoKnowledgeEntryRequest',
  json,
  ($checkedConvert) {
    final val = UndoKnowledgeEntryRequest(
      targetRev: $checkedConvert('target_rev', (v) => (v as num?)?.toInt()),
      revisionId: $checkedConvert('revision_id', (v) => v as String?),
      expectedRev: $checkedConvert('expected_rev', (v) => (v as num?)?.toInt()),
      archiveOnRev1: $checkedConvert('archive_on_rev1', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'targetRev': 'target_rev',
    'revisionId': 'revision_id',
    'expectedRev': 'expected_rev',
    'archiveOnRev1': 'archive_on_rev1',
  },
);

Map<String, dynamic> _$UndoKnowledgeEntryRequestToJson(
  UndoKnowledgeEntryRequest instance,
) => <String, dynamic>{
  'target_rev': ?instance.targetRev,
  'revision_id': ?instance.revisionId,
  'expected_rev': ?instance.expectedRev,
  'archive_on_rev1': ?instance.archiveOnRev1,
};
