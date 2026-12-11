//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'blob.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Blob {
  /// Returns a new [Blob] instance.
  Blob({

     this.sha256,

     this.size,

     this.contentType,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'sha256',
    required: false,
    includeIfNull: false,
  )


  final String? sha256;



  @JsonKey(
    
    name: r'size',
    required: false,
    includeIfNull: false,
  )


  final int? size;



  @JsonKey(
    
    name: r'content_type',
    required: false,
    includeIfNull: false,
  )


  final String? contentType;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Blob &&
      other.sha256 == sha256 &&
      other.size == size &&
      other.contentType == contentType &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        sha256.hashCode +
        size.hashCode +
        contentType.hashCode +
        createdAt.hashCode;

  factory Blob.fromJson(Map<String, dynamic> json) => _$BlobFromJson(json);

  Map<String, dynamic> toJson() => _$BlobToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

