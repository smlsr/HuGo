//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_identity_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotIdentityPutRequest {
  /// Returns a new [BotIdentityPutRequest] instance.
  BotIdentityPutRequest({

    required  this.handle,

     this.peerCard,

     this.timezone,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'handle',
    required: true,
    includeIfNull: false,
  )


  final String handle;



  @JsonKey(
    
    name: r'peer_card',
    required: false,
    includeIfNull: false,
  )


  final String? peerCard;



      /// IANA timezone.
  @JsonKey(
    
    name: r'timezone',
    required: false,
    includeIfNull: false,
  )


  final String? timezone;



  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotIdentityPutRequest &&
      other.handle == handle &&
      other.peerCard == peerCard &&
      other.timezone == timezone &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        handle.hashCode +
        peerCard.hashCode +
        timezone.hashCode +
        expectedVersion.hashCode;

  factory BotIdentityPutRequest.fromJson(Map<String, dynamic> json) => _$BotIdentityPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BotIdentityPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

