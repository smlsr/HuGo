//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'open_tunnel426_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class OpenTunnel426Response {
  /// Returns a new [OpenTunnel426Response] instance.
  OpenTunnel426Response({

    required  this.type,

    required  this.title,

    required  this.status,

    required  this.code,

     this.detail,

     this.pointer,

     this.traceId,

     this.minSupportedVersion,

     this.currentVersion,

     this.updateUrl,

     this.releaseNotesUrl,

     this.message,
  });

  @JsonKey(
    
    name: r'type',
    required: true,
    includeIfNull: false,
  )


  final String type;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final int status;



  @JsonKey(
    
    name: r'code',
    required: true,
    includeIfNull: false,
  )


  final String code;



  @JsonKey(
    
    name: r'detail',
    required: false,
    includeIfNull: false,
  )


  final String? detail;



  @JsonKey(
    
    name: r'pointer',
    required: false,
    includeIfNull: false,
  )


  final String? pointer;



  @JsonKey(
    
    name: r'trace_id',
    required: false,
    includeIfNull: false,
  )


  final String? traceId;



  @JsonKey(
    
    name: r'min_supported_version',
    required: false,
    includeIfNull: false,
  )


  final String? minSupportedVersion;



  @JsonKey(
    
    name: r'current_version',
    required: false,
    includeIfNull: false,
  )


  final String? currentVersion;



  @JsonKey(
    
    name: r'update_url',
    required: false,
    includeIfNull: false,
  )


  final String? updateUrl;



  @JsonKey(
    
    name: r'release_notes_url',
    required: false,
    includeIfNull: false,
  )


  final String? releaseNotesUrl;



  @JsonKey(
    
    name: r'message',
    required: false,
    includeIfNull: false,
  )


  final String? message;





    @override
    bool operator ==(Object other) => identical(this, other) || other is OpenTunnel426Response &&
      other.type == type &&
      other.title == title &&
      other.status == status &&
      other.code == code &&
      other.detail == detail &&
      other.pointer == pointer &&
      other.traceId == traceId &&
      other.minSupportedVersion == minSupportedVersion &&
      other.currentVersion == currentVersion &&
      other.updateUrl == updateUrl &&
      other.releaseNotesUrl == releaseNotesUrl &&
      other.message == message;

    @override
    int get hashCode =>
        type.hashCode +
        title.hashCode +
        status.hashCode +
        code.hashCode +
        detail.hashCode +
        pointer.hashCode +
        traceId.hashCode +
        minSupportedVersion.hashCode +
        currentVersion.hashCode +
        updateUrl.hashCode +
        releaseNotesUrl.hashCode +
        message.hashCode;

  factory OpenTunnel426Response.fromJson(Map<String, dynamic> json) => _$OpenTunnel426ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$OpenTunnel426ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

