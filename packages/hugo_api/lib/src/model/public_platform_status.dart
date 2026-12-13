//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/public_changelog_entry.dart';
import 'package:hugo_api/src/model/public_clients_catalog.dart';
import 'package:hugo_api/src/model/public_cloud_status.dart';
import 'package:hugo_api/src/model/public_platform_links.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_platform_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicPlatformStatus {
  /// Returns a new [PublicPlatformStatus] instance.
  PublicPlatformStatus({

    required  this.schemaVersion,

    required  this.generatedAt,

    required  this.links,

    required  this.cloud,

    required  this.clients,

    required  this.changelog,
  });

          // minimum: 1
          // maximum: 1
  @JsonKey(
    
    name: r'schemaVersion',
    required: true,
    includeIfNull: false,
  )


  final int schemaVersion;



  @JsonKey(
    
    name: r'generatedAt',
    required: true,
    includeIfNull: false,
  )


  final DateTime generatedAt;



  @JsonKey(
    
    name: r'links',
    required: true,
    includeIfNull: false,
  )


  final PublicPlatformLinks links;



  @JsonKey(
    
    name: r'cloud',
    required: true,
    includeIfNull: false,
  )


  final PublicCloudStatus cloud;



  @JsonKey(
    
    name: r'clients',
    required: true,
    includeIfNull: false,
  )


  final PublicClientsCatalog clients;



  @JsonKey(
    
    name: r'changelog',
    required: true,
    includeIfNull: false,
  )


  final List<PublicChangelogEntry> changelog;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicPlatformStatus &&
      other.schemaVersion == schemaVersion &&
      other.generatedAt == generatedAt &&
      other.links == links &&
      other.cloud == cloud &&
      other.clients == clients &&
      other.changelog == changelog;

    @override
    int get hashCode =>
        schemaVersion.hashCode +
        generatedAt.hashCode +
        links.hashCode +
        cloud.hashCode +
        clients.hashCode +
        changelog.hashCode;

  factory PublicPlatformStatus.fromJson(Map<String, dynamic> json) => _$PublicPlatformStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PublicPlatformStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

