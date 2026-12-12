//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_platform_links.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicPlatformLinks {
  /// Returns a new [PublicPlatformLinks] instance.
  PublicPlatformLinks({

    required  this.portalUrl,

    required  this.loginUrl,

    required  this.signupUrl,

    required  this.statusPageUrl,
  });

  @JsonKey(
    
    name: r'portalUrl',
    required: true,
    includeIfNull: false,
  )


  final String portalUrl;



  @JsonKey(
    
    name: r'loginUrl',
    required: true,
    includeIfNull: false,
  )


  final String loginUrl;



  @JsonKey(
    
    name: r'signupUrl',
    required: true,
    includeIfNull: false,
  )


  final String signupUrl;



  @JsonKey(
    
    name: r'statusPageUrl',
    required: true,
    includeIfNull: false,
  )


  final String statusPageUrl;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicPlatformLinks &&
      other.portalUrl == portalUrl &&
      other.loginUrl == loginUrl &&
      other.signupUrl == signupUrl &&
      other.statusPageUrl == statusPageUrl;

    @override
    int get hashCode =>
        portalUrl.hashCode +
        loginUrl.hashCode +
        signupUrl.hashCode +
        statusPageUrl.hashCode;

  factory PublicPlatformLinks.fromJson(Map<String, dynamic> json) => _$PublicPlatformLinksFromJson(json);

  Map<String, dynamic> toJson() => _$PublicPlatformLinksToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

