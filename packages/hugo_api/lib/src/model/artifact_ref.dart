//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'artifact_ref.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ArtifactRef {
  /// Returns a new [ArtifactRef] instance.
  ArtifactRef({

    required  this.blobId,

    required  this.sha256,

     this.mimeType,

     this.filename,

     this.sizeBytes,
  });

  @JsonKey(
    
    name: r'blob_id',
    required: true,
    includeIfNull: false,
  )


  final String blobId;



      /// 64-character lowercase hexadecimal SHA-256 digest.
  @JsonKey(
    
    name: r'sha256',
    required: true,
    includeIfNull: false,
  )


  final String sha256;



  @JsonKey(
    
    name: r'mime_type',
    required: false,
    includeIfNull: false,
  )


  final String? mimeType;



  @JsonKey(
    
    name: r'filename',
    required: false,
    includeIfNull: false,
  )


  final String? filename;



          // minimum: 0
  @JsonKey(
    
    name: r'size_bytes',
    required: false,
    includeIfNull: false,
  )


  final int? sizeBytes;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ArtifactRef &&
      other.blobId == blobId &&
      other.sha256 == sha256 &&
      other.mimeType == mimeType &&
      other.filename == filename &&
      other.sizeBytes == sizeBytes;

    @override
    int get hashCode =>
        blobId.hashCode +
        sha256.hashCode +
        mimeType.hashCode +
        filename.hashCode +
        sizeBytes.hashCode;

  factory ArtifactRef.fromJson(Map<String, dynamic> json) => _$ArtifactRefFromJson(json);

  Map<String, dynamic> toJson() => _$ArtifactRefToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

