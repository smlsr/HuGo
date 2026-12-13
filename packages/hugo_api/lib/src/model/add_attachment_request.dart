//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/attachment_role.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'add_attachment_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AddAttachmentRequest {
  /// Returns a new [AddAttachmentRequest] instance.
  AddAttachmentRequest({

    required  this.sha256,

    required  this.filename,

    required  this.mimeType,

    required  this.sizeBytes,

     this.role,

     this.label,
  });

  @JsonKey(
    
    name: r'sha256',
    required: true,
    includeIfNull: false,
  )


  final String sha256;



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
    
    name: r'role',
    required: false,
    includeIfNull: false,
  )


  final AttachmentRole? role;



  @JsonKey(
    
    name: r'label',
    required: false,
    includeIfNull: false,
  )


  final String? label;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AddAttachmentRequest &&
      other.sha256 == sha256 &&
      other.filename == filename &&
      other.mimeType == mimeType &&
      other.sizeBytes == sizeBytes &&
      other.role == role &&
      other.label == label;

    @override
    int get hashCode =>
        sha256.hashCode +
        filename.hashCode +
        mimeType.hashCode +
        sizeBytes.hashCode +
        role.hashCode +
        label.hashCode;

  factory AddAttachmentRequest.fromJson(Map<String, dynamic> json) => _$AddAttachmentRequestFromJson(json);

  Map<String, dynamic> toJson() => _$AddAttachmentRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

