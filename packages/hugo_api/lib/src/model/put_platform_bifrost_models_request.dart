//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_platform_bifrost_models_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutPlatformBifrostModelsRequest {
  /// Returns a new [PutPlatformBifrostModelsRequest] instance.
  PutPlatformBifrostModelsRequest({

    required  this.enabledModels,

     this.reason,
  });

  @JsonKey(
    
    name: r'enabled_models',
    required: true,
    includeIfNull: false,
  )


  final List<String> enabledModels;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutPlatformBifrostModelsRequest &&
      other.enabledModels == enabledModels &&
      other.reason == reason;

    @override
    int get hashCode =>
        enabledModels.hashCode +
        reason.hashCode;

  factory PutPlatformBifrostModelsRequest.fromJson(Map<String, dynamic> json) => _$PutPlatformBifrostModelsRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutPlatformBifrostModelsRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

