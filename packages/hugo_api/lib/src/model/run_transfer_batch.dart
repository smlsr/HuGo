//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/run_transfer.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_transfer_batch.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunTransferBatch {
  /// Returns a new [RunTransferBatch] instance.
  RunTransferBatch({

    required  this.batchId,

     this.botId,

    required  this.items,
  });

  @JsonKey(
    
    name: r'batch_id',
    required: true,
    includeIfNull: false,
  )


  final String batchId;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<RunTransfer> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunTransferBatch &&
      other.batchId == batchId &&
      other.botId == botId &&
      other.items == items;

    @override
    int get hashCode =>
        batchId.hashCode +
        botId.hashCode +
        items.hashCode;

  factory RunTransferBatch.fromJson(Map<String, dynamic> json) => _$RunTransferBatchFromJson(json);

  Map<String, dynamic> toJson() => _$RunTransferBatchToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

