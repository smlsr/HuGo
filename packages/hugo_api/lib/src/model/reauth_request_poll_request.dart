//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reauth_request_poll_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ReauthRequestPollRequest {
  /// Returns a new [ReauthRequestPollRequest] instance.
  ReauthRequestPollRequest({

    required  this.pollSecret,
  });

  @JsonKey(
    
    name: r'poll_secret',
    required: true,
    includeIfNull: false,
  )


  final String pollSecret;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ReauthRequestPollRequest &&
      other.pollSecret == pollSecret;

    @override
    int get hashCode =>
        pollSecret.hashCode;

  factory ReauthRequestPollRequest.fromJson(Map<String, dynamic> json) => _$ReauthRequestPollRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ReauthRequestPollRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

