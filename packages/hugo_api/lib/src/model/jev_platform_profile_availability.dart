//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_platform_profile_availability.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevPlatformProfileAvailability {
  /// Returns a new [JevPlatformProfileAvailability] instance.
  JevPlatformProfileAvailability({

    required  this.profile,

    required  this.enabledForTeam,
  });

  @JsonKey(
    
    name: r'profile',
    required: true,
    includeIfNull: false,
  )


  final JevRoutingProfile profile;



  @JsonKey(
    
    name: r'enabled_for_team',
    required: true,
    includeIfNull: false,
  )


  final bool enabledForTeam;





    @override
    bool operator ==(Object other) => identical(this, other) || other is JevPlatformProfileAvailability &&
      other.profile == profile &&
      other.enabledForTeam == enabledForTeam;

    @override
    int get hashCode =>
        profile.hashCode +
        enabledForTeam.hashCode;

  factory JevPlatformProfileAvailability.fromJson(Map<String, dynamic> json) => _$JevPlatformProfileAvailabilityFromJson(json);

  Map<String, dynamic> toJson() => _$JevPlatformProfileAvailabilityToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

