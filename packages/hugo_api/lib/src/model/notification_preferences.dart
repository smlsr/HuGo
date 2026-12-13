//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'notification_preferences.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class NotificationPreferences {
  /// Returns a new [NotificationPreferences] instance.
  NotificationPreferences({

     this.reauthAlerts,

     this.approvalAlerts,

     this.systemAlerts,

     this.quietHoursStart,

     this.quietHoursEnd,
  });

  @JsonKey(
    
    name: r'reauth_alerts',
    required: false,
    includeIfNull: false,
  )


  final bool? reauthAlerts;



  @JsonKey(
    
    name: r'approval_alerts',
    required: false,
    includeIfNull: false,
  )


  final bool? approvalAlerts;



  @JsonKey(
    
    name: r'system_alerts',
    required: false,
    includeIfNull: false,
  )


  final bool? systemAlerts;



      /// Optional HH:MM local quiet-hours start.
  @JsonKey(
    
    name: r'quiet_hours_start',
    required: false,
    includeIfNull: false,
  )


  final String? quietHoursStart;



      /// Optional HH:MM local quiet-hours end.
  @JsonKey(
    
    name: r'quiet_hours_end',
    required: false,
    includeIfNull: false,
  )


  final String? quietHoursEnd;





    @override
    bool operator ==(Object other) => identical(this, other) || other is NotificationPreferences &&
      other.reauthAlerts == reauthAlerts &&
      other.approvalAlerts == approvalAlerts &&
      other.systemAlerts == systemAlerts &&
      other.quietHoursStart == quietHoursStart &&
      other.quietHoursEnd == quietHoursEnd;

    @override
    int get hashCode =>
        reauthAlerts.hashCode +
        approvalAlerts.hashCode +
        systemAlerts.hashCode +
        quietHoursStart.hashCode +
        quietHoursEnd.hashCode;

  factory NotificationPreferences.fromJson(Map<String, dynamic> json) => _$NotificationPreferencesFromJson(json);

  Map<String, dynamic> toJson() => _$NotificationPreferencesToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

