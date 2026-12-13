//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/byok_provider.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_byok_key_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateByokKeyRequest {
  /// Returns a new [CreateByokKeyRequest] instance.
  CreateByokKeyRequest({

    required  this.provider,

    required  this.label,

    required  this.apiKey,

     this.baseUrl,
  });

  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final ByokProvider provider;



  @JsonKey(
    
    name: r'label',
    required: true,
    includeIfNull: false,
  )


  final String label;



  @JsonKey(
    
    name: r'api_key',
    required: true,
    includeIfNull: false,
  )


  final String apiKey;



  @JsonKey(
    
    name: r'base_url',
    required: false,
    includeIfNull: false,
  )


  final String? baseUrl;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateByokKeyRequest &&
      other.provider == provider &&
      other.label == label &&
      other.apiKey == apiKey &&
      other.baseUrl == baseUrl;

    @override
    int get hashCode =>
        provider.hashCode +
        label.hashCode +
        apiKey.hashCode +
        baseUrl.hashCode;

  factory CreateByokKeyRequest.fromJson(Map<String, dynamic> json) => _$CreateByokKeyRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateByokKeyRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

