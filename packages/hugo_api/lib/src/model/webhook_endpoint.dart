//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'webhook_endpoint.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class WebhookEndpoint {
  /// Returns a new [WebhookEndpoint] instance.
  WebhookEndpoint({

     this.id,

     this.routineId,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is WebhookEndpoint &&
      other.id == id &&
      other.routineId == routineId &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        routineId.hashCode +
        createdAt.hashCode;

  factory WebhookEndpoint.fromJson(Map<String, dynamic> json) => _$WebhookEndpointFromJson(json);

  Map<String, dynamic> toJson() => _$WebhookEndpointToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

