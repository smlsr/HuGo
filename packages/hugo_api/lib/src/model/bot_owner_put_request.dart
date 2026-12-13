//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_owner_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotOwnerPutRequest {
  /// Returns a new [BotOwnerPutRequest] instance.
  BotOwnerPutRequest({

    required  this.ownerUserId,
  });

  @JsonKey(
    
    name: r'owner_user_id',
    required: true,
    includeIfNull: false,
  )


  final String ownerUserId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotOwnerPutRequest &&
      other.ownerUserId == ownerUserId;

    @override
    int get hashCode =>
        ownerUserId.hashCode;

  factory BotOwnerPutRequest.fromJson(Map<String, dynamic> json) => _$BotOwnerPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BotOwnerPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

