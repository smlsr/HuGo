//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_message_block.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunMessageBlock {
  /// Returns a new [RunMessageBlock] instance.
  RunMessageBlock({

    required  this.kind,

     this.text,

     this.ref,

     this.mimeType,

     this.blobId,

     this.name,
  });

  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'text',
    required: false,
    includeIfNull: false,
  )


  final String? text;



  @JsonKey(
    
    name: r'ref',
    required: false,
    includeIfNull: false,
  )


  final String? ref;



  @JsonKey(
    
    name: r'mime_type',
    required: false,
    includeIfNull: false,
  )


  final String? mimeType;



  @JsonKey(
    
    name: r'blob_id',
    required: false,
    includeIfNull: false,
  )


  final String? blobId;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunMessageBlock &&
      other.kind == kind &&
      other.text == text &&
      other.ref == ref &&
      other.mimeType == mimeType &&
      other.blobId == blobId &&
      other.name == name;

    @override
    int get hashCode =>
        kind.hashCode +
        text.hashCode +
        ref.hashCode +
        mimeType.hashCode +
        blobId.hashCode +
        name.hashCode;

  factory RunMessageBlock.fromJson(Map<String, dynamic> json) => _$RunMessageBlockFromJson(json);

  Map<String, dynamic> toJson() => _$RunMessageBlockToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

