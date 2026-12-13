// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run_transfer_batch.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunTransferBatchCWProxy {
  RunTransferBatch batchId(String batchId);

  RunTransferBatch botId(String? botId);

  RunTransferBatch items(List<RunTransfer> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunTransferBatch(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunTransferBatch(...).copyWith(id: 12, name: "My name")
  /// ````
  RunTransferBatch call({
    String batchId,
    String? botId,
    List<RunTransfer> items,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRunTransferBatch.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRunTransferBatch.copyWith.fieldName(...)`
class _$RunTransferBatchCWProxyImpl implements _$RunTransferBatchCWProxy {
  const _$RunTransferBatchCWProxyImpl(this._value);

  final RunTransferBatch _value;

  @override
  RunTransferBatch batchId(String batchId) => this(batchId: batchId);

  @override
  RunTransferBatch botId(String? botId) => this(botId: botId);

  @override
  RunTransferBatch items(List<RunTransfer> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunTransferBatch(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunTransferBatch(...).copyWith(id: 12, name: "My name")
  /// ````
  RunTransferBatch call({
    Object? batchId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return RunTransferBatch(
      batchId: batchId == const $CopyWithPlaceholder()
          ? _value.batchId
          // ignore: cast_nullable_to_non_nullable
          : batchId as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<RunTransfer>,
    );
  }
}

extension $RunTransferBatchCopyWith on RunTransferBatch {
  /// Returns a callable class that can be used as follows: `instanceOfRunTransferBatch.copyWith(...)` or like so:`instanceOfRunTransferBatch.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunTransferBatchCWProxy get copyWith => _$RunTransferBatchCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RunTransferBatch _$RunTransferBatchFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'RunTransferBatch',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['batch_id', 'items']);
        final val = RunTransferBatch(
          batchId: $checkedConvert('batch_id', (v) => v as String),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          items: $checkedConvert(
            'items',
            (v) => (v as List<dynamic>)
                .map((e) => RunTransfer.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {'batchId': 'batch_id', 'botId': 'bot_id'},
    );

Map<String, dynamic> _$RunTransferBatchToJson(RunTransferBatch instance) =>
    <String, dynamic>{
      'batch_id': instance.batchId,
      'bot_id': ?instance.botId,
      'items': instance.items.map((e) => e.toJson()).toList(),
    };
