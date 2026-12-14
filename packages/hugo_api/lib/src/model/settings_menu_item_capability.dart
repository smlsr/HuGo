//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'settings_menu_item_capability.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SettingsMenuItemCapability {
  /// Returns a new [SettingsMenuItemCapability] instance.
  SettingsMenuItemCapability({

    required  this.visible,

    required  this.enabled,

    required  this.personalAllowed,

    required  this.teamSharedCount,

    required  this.reason,
  });

  @JsonKey(
    
    name: r'visible',
    required: true,
    includeIfNull: false,
  )


  final bool visible;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'personal_allowed',
    required: true,
    includeIfNull: false,
  )


  final bool personalAllowed;



          // minimum: 0
  @JsonKey(
    
    name: r'team_shared_count',
    required: true,
    includeIfNull: false,
  )


  final int teamSharedCount;



  @JsonKey(
    
    name: r'reason',
    required: true,
    includeIfNull: false,
  )


  final String reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SettingsMenuItemCapability &&
      other.visible == visible &&
      other.enabled == enabled &&
      other.personalAllowed == personalAllowed &&
      other.teamSharedCount == teamSharedCount &&
      other.reason == reason;

    @override
    int get hashCode =>
        visible.hashCode +
        enabled.hashCode +
        personalAllowed.hashCode +
        teamSharedCount.hashCode +
        reason.hashCode;

  factory SettingsMenuItemCapability.fromJson(Map<String, dynamic> json) => _$SettingsMenuItemCapabilityFromJson(json);

  Map<String, dynamic> toJson() => _$SettingsMenuItemCapabilityToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

