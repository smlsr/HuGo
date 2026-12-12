//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'integration_discover_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class IntegrationDiscoverRequest {
  /// Returns a new [IntegrationDiscoverRequest] instance.
  IntegrationDiscoverRequest({

    required  this.domain,

     this.botId,

     this.url,
  });

  @JsonKey(
    
    name: r'domain',
    required: true,
    includeIfNull: false,
  )


  final String domain;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'url',
    required: false,
    includeIfNull: false,
  )


  final String? url;





    @override
    bool operator ==(Object other) => identical(this, other) || other is IntegrationDiscoverRequest &&
      other.domain == domain &&
      other.botId == botId &&
      other.url == url;

    @override
    int get hashCode =>
        domain.hashCode +
        botId.hashCode +
        url.hashCode;

  factory IntegrationDiscoverRequest.fromJson(Map<String, dynamic> json) => _$IntegrationDiscoverRequestFromJson(json);

  Map<String, dynamic> toJson() => _$IntegrationDiscoverRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

