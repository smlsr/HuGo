//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'pin_storage_object_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PinStorageObjectRequest {
  /// Returns a new [PinStorageObjectRequest] instance.
  PinStorageObjectRequest({

     this.deviceId,
  });

  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PinStorageObjectRequest &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        deviceId.hashCode;

  factory PinStorageObjectRequest.fromJson(Map<String, dynamic> json) => _$PinStorageObjectRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PinStorageObjectRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

