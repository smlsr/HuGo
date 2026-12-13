//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'cancel_assignment_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CancelAssignmentRequest {
  /// Returns a new [CancelAssignmentRequest] instance.
  CancelAssignmentRequest({

     this.reason,
  });

  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CancelAssignmentRequest &&
      other.reason == reason;

    @override
    int get hashCode =>
        reason.hashCode;

  factory CancelAssignmentRequest.fromJson(Map<String, dynamic> json) => _$CancelAssignmentRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CancelAssignmentRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

