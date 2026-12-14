//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_platform_jev_settings_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutPlatformJevSettingsRequest {
  /// Returns a new [PutPlatformJevSettingsRequest] instance.
  PutPlatformJevSettingsRequest({

    required  this.enabled,

    required  this.classifierModel,

    required  this.dipFeeMicros,

     this.includeClassifierTokens,

     this.expectedVersion,

     this.reason,
  });

  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'classifier_model',
    required: true,
    includeIfNull: false,
  )


  final String classifierModel;



          // minimum: 0
          // maximum: 100000000
  @JsonKey(
    
    name: r'dip_fee_micros',
    required: true,
    includeIfNull: false,
  )


  final int dipFeeMicros;



  @JsonKey(
    
    name: r'include_classifier_tokens',
    required: false,
    includeIfNull: false,
  )


  final bool? includeClassifierTokens;



          // minimum: 1
  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutPlatformJevSettingsRequest &&
      other.enabled == enabled &&
      other.classifierModel == classifierModel &&
      other.dipFeeMicros == dipFeeMicros &&
      other.includeClassifierTokens == includeClassifierTokens &&
      other.expectedVersion == expectedVersion &&
      other.reason == reason;

    @override
    int get hashCode =>
        enabled.hashCode +
        classifierModel.hashCode +
        dipFeeMicros.hashCode +
        includeClassifierTokens.hashCode +
        expectedVersion.hashCode +
        reason.hashCode;

  factory PutPlatformJevSettingsRequest.fromJson(Map<String, dynamic> json) => _$PutPlatformJevSettingsRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutPlatformJevSettingsRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

