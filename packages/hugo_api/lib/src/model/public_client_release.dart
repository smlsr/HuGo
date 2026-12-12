//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/public_client_channel.dart';
import 'package:hugo_api/src/model/public_client_download.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_client_release.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicClientRelease {
  /// Returns a new [PublicClientRelease] instance.
  PublicClientRelease({

    required  this.platform,

    required  this.channel,

    required  this.version,

    required  this.baseVersion,

    required  this.releasedAt,

     this.buildNumber,

     this.minSupportedVersion,

     this.forceUpdateBelow,

     this.requirements,

     this.signing,

     this.appcastUrl,

     this.installCommand,

    required  this.downloads,
  });

  @JsonKey(
    
    name: r'platform',
    required: true,
    includeIfNull: false,
  )


  final String platform;



  @JsonKey(
    
    name: r'channel',
    required: true,
    includeIfNull: false,
  )


  final PublicClientChannel channel;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final String version;



  @JsonKey(
    
    name: r'baseVersion',
    required: true,
    includeIfNull: false,
  )


  final String baseVersion;



  @JsonKey(
    
    name: r'releasedAt',
    required: true,
    includeIfNull: false,
  )


  final String releasedAt;



  @JsonKey(
    
    name: r'buildNumber',
    required: false,
    includeIfNull: false,
  )


  final String? buildNumber;



  @JsonKey(
    
    name: r'minSupportedVersion',
    required: false,
    includeIfNull: false,
  )


  final String? minSupportedVersion;



  @JsonKey(
    
    name: r'forceUpdateBelow',
    required: false,
    includeIfNull: false,
  )


  final String? forceUpdateBelow;



  @JsonKey(
    
    name: r'requirements',
    required: false,
    includeIfNull: false,
  )


  final String? requirements;



  @JsonKey(
    
    name: r'signing',
    required: false,
    includeIfNull: false,
  )


  final String? signing;



  @JsonKey(
    
    name: r'appcastUrl',
    required: false,
    includeIfNull: false,
  )


  final String? appcastUrl;



  @JsonKey(
    
    name: r'installCommand',
    required: false,
    includeIfNull: false,
  )


  final String? installCommand;



  @JsonKey(
    
    name: r'downloads',
    required: true,
    includeIfNull: false,
  )


  final List<PublicClientDownload> downloads;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicClientRelease &&
      other.platform == platform &&
      other.channel == channel &&
      other.version == version &&
      other.baseVersion == baseVersion &&
      other.releasedAt == releasedAt &&
      other.buildNumber == buildNumber &&
      other.minSupportedVersion == minSupportedVersion &&
      other.forceUpdateBelow == forceUpdateBelow &&
      other.requirements == requirements &&
      other.signing == signing &&
      other.appcastUrl == appcastUrl &&
      other.installCommand == installCommand &&
      other.downloads == downloads;

    @override
    int get hashCode =>
        platform.hashCode +
        channel.hashCode +
        version.hashCode +
        baseVersion.hashCode +
        releasedAt.hashCode +
        buildNumber.hashCode +
        minSupportedVersion.hashCode +
        forceUpdateBelow.hashCode +
        requirements.hashCode +
        signing.hashCode +
        appcastUrl.hashCode +
        installCommand.hashCode +
        downloads.hashCode;

  factory PublicClientRelease.fromJson(Map<String, dynamic> json) => _$PublicClientReleaseFromJson(json);

  Map<String, dynamic> toJson() => _$PublicClientReleaseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

