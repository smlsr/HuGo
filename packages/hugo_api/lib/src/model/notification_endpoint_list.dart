//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/notification_endpoint.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'notification_endpoint_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class NotificationEndpointList {
  /// Returns a new [NotificationEndpointList] instance.
  NotificationEndpointList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<NotificationEndpoint> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is NotificationEndpointList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory NotificationEndpointList.fromJson(Map<String, dynamic> json) => _$NotificationEndpointListFromJson(json);

  Map<String, dynamic> toJson() => _$NotificationEndpointListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

