//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/attachment_direction.dart';
import 'package:hugo_api/src/model/attachment_role.dart';
import 'package:hugo_api/src/model/attachment_source.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'attachment.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Attachment {
  /// Returns a new [Attachment] instance.
  Attachment({

    required  this.id,

     this.accountId,

     this.botId,

     this.runId,

     this.conversationId,

     this.assignmentId,

     this.routineId,

     this.routineFireId,

     this.boardPostId,

     this.dmMessageId,

     this.transferId,

    required  this.direction,

    required  this.role,

    required  this.source_,

    required  this.filename,

    required  this.mimeType,

    required  this.sizeBytes,

    required  this.sha256,

     this.label,

     this.standing,

     this.createdByKind,

     this.createdById,

     this.tainted,

     this.createdAt,

     this.deletedAt,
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
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'assignment_id',
    required: false,
    includeIfNull: false,
  )


  final String? assignmentId;



  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



      /// Routine fire identifier (32-char lowercase hex SHA-256 prefix).
  @JsonKey(
    
    name: r'routine_fire_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineFireId;



  @JsonKey(
    
    name: r'board_post_id',
    required: false,
    includeIfNull: false,
  )


  final String? boardPostId;



  @JsonKey(
    
    name: r'dm_message_id',
    required: false,
    includeIfNull: false,
  )


  final String? dmMessageId;



  @JsonKey(
    
    name: r'transfer_id',
    required: false,
    includeIfNull: false,
  )


  final String? transferId;



  @JsonKey(
    
    name: r'direction',
    required: true,
    includeIfNull: false,
  )


  final AttachmentDirection direction;



  @JsonKey(
    
    name: r'role',
    required: true,
    includeIfNull: false,
  )


  final AttachmentRole role;



  @JsonKey(
    
    name: r'source',
    required: true,
    includeIfNull: false,
  )


  final AttachmentSource source_;



  @JsonKey(
    
    name: r'filename',
    required: true,
    includeIfNull: false,
  )


  final String filename;



  @JsonKey(
    
    name: r'mime_type',
    required: true,
    includeIfNull: false,
  )


  final String mimeType;



  @JsonKey(
    
    name: r'size_bytes',
    required: true,
    includeIfNull: false,
  )


  final int sizeBytes;



  @JsonKey(
    
    name: r'sha256',
    required: true,
    includeIfNull: false,
  )


  final String sha256;



  @JsonKey(
    
    name: r'label',
    required: false,
    includeIfNull: false,
  )


  final String? label;



      /// Routine standing input handed to every fire.
  @JsonKey(
    
    name: r'standing',
    required: false,
    includeIfNull: false,
  )


  final bool? standing;



      /// Actor kind.
  @JsonKey(
    
    name: r'created_by_kind',
    required: false,
    includeIfNull: false,
  )


  final AttachmentCreatedByKindEnum? createdByKind;



  @JsonKey(
    
    name: r'created_by_id',
    required: false,
    includeIfNull: false,
  )


  final String? createdById;



      /// True unless a person uploaded it.
  @JsonKey(
    
    name: r'tainted',
    required: false,
    includeIfNull: false,
  )


  final bool? tainted;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'deleted_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? deletedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Attachment &&
      other.id == id &&
      other.accountId == accountId &&
      other.botId == botId &&
      other.runId == runId &&
      other.conversationId == conversationId &&
      other.assignmentId == assignmentId &&
      other.routineId == routineId &&
      other.routineFireId == routineFireId &&
      other.boardPostId == boardPostId &&
      other.dmMessageId == dmMessageId &&
      other.transferId == transferId &&
      other.direction == direction &&
      other.role == role &&
      other.source_ == source_ &&
      other.filename == filename &&
      other.mimeType == mimeType &&
      other.sizeBytes == sizeBytes &&
      other.sha256 == sha256 &&
      other.label == label &&
      other.standing == standing &&
      other.createdByKind == createdByKind &&
      other.createdById == createdById &&
      other.tainted == tainted &&
      other.createdAt == createdAt &&
      other.deletedAt == deletedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        botId.hashCode +
        runId.hashCode +
        conversationId.hashCode +
        assignmentId.hashCode +
        routineId.hashCode +
        routineFireId.hashCode +
        boardPostId.hashCode +
        dmMessageId.hashCode +
        transferId.hashCode +
        direction.hashCode +
        role.hashCode +
        source_.hashCode +
        filename.hashCode +
        mimeType.hashCode +
        sizeBytes.hashCode +
        sha256.hashCode +
        label.hashCode +
        standing.hashCode +
        createdByKind.hashCode +
        createdById.hashCode +
        tainted.hashCode +
        createdAt.hashCode +
        deletedAt.hashCode;

  factory Attachment.fromJson(Map<String, dynamic> json) => _$AttachmentFromJson(json);

  Map<String, dynamic> toJson() => _$AttachmentToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Actor kind.
enum AttachmentCreatedByKindEnum {
@JsonValue(r'user')
user(r'user'),
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'system')
system(r'system');

const AttachmentCreatedByKindEnum(this.value);

final String value;

@override
String toString() => value;
}


