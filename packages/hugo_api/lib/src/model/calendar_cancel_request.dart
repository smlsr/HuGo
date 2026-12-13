//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'calendar_cancel_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CalendarCancelRequest {
  /// Returns a new [CalendarCancelRequest] instance.
  CalendarCancelRequest({

     this.reason,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CalendarCancelRequest &&
      other.reason == reason &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        reason.hashCode +
        expectedVersion.hashCode;

  factory CalendarCancelRequest.fromJson(Map<String, dynamic> json) => _$CalendarCancelRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CalendarCancelRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

