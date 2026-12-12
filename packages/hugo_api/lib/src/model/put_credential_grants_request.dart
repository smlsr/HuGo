//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_credential_grants_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutCredentialGrantsRequest {
  /// Returns a new [PutCredentialGrantsRequest] instance.
  PutCredentialGrantsRequest({

    required  this.allowedBotIds,
  });

  @JsonKey(
    
    name: r'allowed_bot_ids',
    required: true,
    includeIfNull: false,
  )


  final List<String> allowedBotIds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutCredentialGrantsRequest &&
      other.allowedBotIds == allowedBotIds;

    @override
    int get hashCode =>
        allowedBotIds.hashCode;

  factory PutCredentialGrantsRequest.fromJson(Map<String, dynamic> json) => _$PutCredentialGrantsRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutCredentialGrantsRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

