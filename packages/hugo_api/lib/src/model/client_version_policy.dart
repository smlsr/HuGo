//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/client_platform.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'client_version_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ClientVersionPolicy {
  /// Returns a new [ClientVersionPolicy] instance.
  ClientVersionPolicy({

    required  this.platform,

    required  this.minSupportedVersion,

    required  this.recommendedVersion,

    required  this.forceUpdate,

    required  this.updateUrl,

     this.releaseNotesUrl,

     this.message,

     this.updatedBy,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'platform',
    required: true,
    includeIfNull: false,
  )


  final ClientPlatform platform;



  @JsonKey(
    
    name: r'min_supported_version',
    required: true,
    includeIfNull: false,
  )


  final String minSupportedVersion;



  @JsonKey(
    
    name: r'recommended_version',
    required: true,
    includeIfNull: false,
  )


  final String recommendedVersion;



  @JsonKey(
    
    name: r'force_update',
    required: true,
    includeIfNull: false,
  )


  final bool forceUpdate;



  @JsonKey(
    
    name: r'update_url',
    required: true,
    includeIfNull: false,
  )


  final String updateUrl;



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



  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ClientVersionPolicy &&
      other.platform == platform &&
      other.minSupportedVersion == minSupportedVersion &&
      other.recommendedVersion == recommendedVersion &&
      other.forceUpdate == forceUpdate &&
      other.updateUrl == updateUrl &&
      other.releaseNotesUrl == releaseNotesUrl &&
      other.message == message &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        platform.hashCode +
        minSupportedVersion.hashCode +
        recommendedVersion.hashCode +
        forceUpdate.hashCode +
        updateUrl.hashCode +
        releaseNotesUrl.hashCode +
        message.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode;

  factory ClientVersionPolicy.fromJson(Map<String, dynamic> json) => _$ClientVersionPolicyFromJson(json);

  Map<String, dynamic> toJson() => _$ClientVersionPolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

