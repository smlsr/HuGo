//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/run_transfer_mode.dart';
import 'package:hugo_api/src/model/run_transfer_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_transfer.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunTransfer {
  /// Returns a new [RunTransfer] instance.
  RunTransfer({

    required  this.id,

     this.accountId,

     this.botId,

    required  this.runId,

     this.batchId,

     this.sourceDeviceId,

     this.targetDeviceId,

    required  this.mode,

    required  this.status,

     this.fromFence,

     this.toFence,

     this.snapshotSha256,

     this.manifestSha256,

     this.promptPackSha,

     this.kvSnapshotVersion,

     this.attachmentCount,

     this.bytesTotal,

     this.bytesMoved,

     this.failureCode,

     this.reason,

     this.requestedByKind,

     this.requestedById,

     this.createdAt,

     this.updatedAt,

     this.completedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'run_id',
    required: true,
    includeIfNull: false,
  )


  final String runId;



  @JsonKey(
    
    name: r'batch_id',
    required: false,
    includeIfNull: false,
  )


  final String? batchId;



  @JsonKey(
    
    name: r'source_device_id',
    required: false,
    includeIfNull: false,
  )


  final String? sourceDeviceId;



  @JsonKey(
    
    name: r'target_device_id',
    required: false,
    includeIfNull: false,
  )


  final String? targetDeviceId;



  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final RunTransferMode mode;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final RunTransferStatus status;



  @JsonKey(
    
    name: r'from_fence',
    required: false,
    includeIfNull: false,
  )


  final int? fromFence;



  @JsonKey(
    
    name: r'to_fence',
    required: false,
    includeIfNull: false,
  )


  final int? toFence;



  @JsonKey(
    
    name: r'snapshot_sha256',
    required: false,
    includeIfNull: false,
  )


  final String? snapshotSha256;



  @JsonKey(
    
    name: r'manifest_sha256',
    required: false,
    includeIfNull: false,
  )


  final String? manifestSha256;



  @JsonKey(
    
    name: r'prompt_pack_sha',
    required: false,
    includeIfNull: false,
  )


  final String? promptPackSha;



  @JsonKey(
    
    name: r'kv_snapshot_version',
    required: false,
    includeIfNull: false,
  )


  final int? kvSnapshotVersion;



  @JsonKey(
    
    name: r'attachment_count',
    required: false,
    includeIfNull: false,
  )


  final int? attachmentCount;



  @JsonKey(
    
    name: r'bytes_total',
    required: false,
    includeIfNull: false,
  )


  final int? bytesTotal;



  @JsonKey(
    
    name: r'bytes_moved',
    required: false,
    includeIfNull: false,
  )


  final int? bytesMoved;



  @JsonKey(
    
    name: r'failure_code',
    required: false,
    includeIfNull: false,
  )


  final String? failureCode;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Actor kind.
  @JsonKey(
    
    name: r'requested_by_kind',
    required: false,
    includeIfNull: false,
  )


  final RunTransferRequestedByKindEnum? requestedByKind;



  @JsonKey(
    
    name: r'requested_by_id',
    required: false,
    includeIfNull: false,
  )


  final String? requestedById;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



  @JsonKey(
    
    name: r'completed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? completedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunTransfer &&
      other.id == id &&
      other.accountId == accountId &&
      other.botId == botId &&
      other.runId == runId &&
      other.batchId == batchId &&
      other.sourceDeviceId == sourceDeviceId &&
      other.targetDeviceId == targetDeviceId &&
      other.mode == mode &&
      other.status == status &&
      other.fromFence == fromFence &&
      other.toFence == toFence &&
      other.snapshotSha256 == snapshotSha256 &&
      other.manifestSha256 == manifestSha256 &&
      other.promptPackSha == promptPackSha &&
      other.kvSnapshotVersion == kvSnapshotVersion &&
      other.attachmentCount == attachmentCount &&
      other.bytesTotal == bytesTotal &&
      other.bytesMoved == bytesMoved &&
      other.failureCode == failureCode &&
      other.reason == reason &&
      other.requestedByKind == requestedByKind &&
      other.requestedById == requestedById &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt &&
      other.completedAt == completedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        botId.hashCode +
        runId.hashCode +
        batchId.hashCode +
        sourceDeviceId.hashCode +
        targetDeviceId.hashCode +
        mode.hashCode +
        status.hashCode +
        fromFence.hashCode +
        toFence.hashCode +
        snapshotSha256.hashCode +
        manifestSha256.hashCode +
        promptPackSha.hashCode +
        kvSnapshotVersion.hashCode +
        attachmentCount.hashCode +
        bytesTotal.hashCode +
        bytesMoved.hashCode +
        failureCode.hashCode +
        reason.hashCode +
        requestedByKind.hashCode +
        requestedById.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode +
        completedAt.hashCode;

  factory RunTransfer.fromJson(Map<String, dynamic> json) => _$RunTransferFromJson(json);

  Map<String, dynamic> toJson() => _$RunTransferToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Actor kind.
enum RunTransferRequestedByKindEnum {
@JsonValue(r'user')
user(r'user'),
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'system')
system(r'system');

const RunTransferRequestedByKindEnum(this.value);

final String value;

@override
String toString() => value;
}


