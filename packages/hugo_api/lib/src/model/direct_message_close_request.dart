//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'direct_message_close_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DirectMessageCloseRequest {
  /// Returns a new [DirectMessageCloseRequest] instance.
  DirectMessageCloseRequest({

     this.reason,
  });

  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DirectMessageCloseRequest &&
      other.reason == reason;

    @override
    int get hashCode =>
        reason.hashCode;

  factory DirectMessageCloseRequest.fromJson(Map<String, dynamic> json) => _$DirectMessageCloseRequestFromJson(json);

  Map<String, dynamic> toJson() => _$DirectMessageCloseRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

