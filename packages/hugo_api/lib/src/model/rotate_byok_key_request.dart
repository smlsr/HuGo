//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'rotate_byok_key_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RotateByokKeyRequest {
  /// Returns a new [RotateByokKeyRequest] instance.
  RotateByokKeyRequest({

    required  this.apiKey,

     this.label,

     this.baseUrl,
  });

  @JsonKey(
    
    name: r'api_key',
    required: true,
    includeIfNull: false,
  )


  final String apiKey;



  @JsonKey(
    
    name: r'label',
    required: false,
    includeIfNull: false,
  )


  final String? label;



  @JsonKey(
    
    name: r'base_url',
    required: false,
    includeIfNull: false,
  )


  final String? baseUrl;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RotateByokKeyRequest &&
      other.apiKey == apiKey &&
      other.label == label &&
      other.baseUrl == baseUrl;

    @override
    int get hashCode =>
        apiKey.hashCode +
        label.hashCode +
        baseUrl.hashCode;

  factory RotateByokKeyRequest.fromJson(Map<String, dynamic> json) => _$RotateByokKeyRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RotateByokKeyRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

