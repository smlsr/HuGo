//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_client_download.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicClientDownload {
  /// Returns a new [PublicClientDownload] instance.
  PublicClientDownload({

    required  this.label,

    required  this.kind,

    required  this.arch,

    required  this.url,

    required  this.sha256,

    required  this.sizeBytes,
  });

  @JsonKey(
    
    name: r'label',
    required: true,
    includeIfNull: false,
  )


  final String label;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'arch',
    required: true,
    includeIfNull: false,
  )


  final String arch;



  @JsonKey(
    
    name: r'url',
    required: true,
    includeIfNull: false,
  )


  final String url;



  @JsonKey(
    
    name: r'sha256',
    required: true,
    includeIfNull: false,
  )


  final String sha256;



          // minimum: 0
  @JsonKey(
    
    name: r'sizeBytes',
    required: true,
    includeIfNull: false,
  )


  final int sizeBytes;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicClientDownload &&
      other.label == label &&
      other.kind == kind &&
      other.arch == arch &&
      other.url == url &&
      other.sha256 == sha256 &&
      other.sizeBytes == sizeBytes;

    @override
    int get hashCode =>
        label.hashCode +
        kind.hashCode +
        arch.hashCode +
        url.hashCode +
        sha256.hashCode +
        sizeBytes.hashCode;

  factory PublicClientDownload.fromJson(Map<String, dynamic> json) => _$PublicClientDownloadFromJson(json);

  Map<String, dynamic> toJson() => _$PublicClientDownloadToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

