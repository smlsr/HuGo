//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'update_user_byok_model_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpdateUserByokModelRequest {
  /// Returns a new [UpdateUserByokModelRequest] instance.
  UpdateUserByokModelRequest({

     this.displayName,

     this.enabled,

     this.supportsTools,

     this.supportsVision,

     this.contextWindow,
  });

  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'supports_tools',
    required: false,
    includeIfNull: false,
  )


  final bool? supportsTools;



  @JsonKey(
    
    name: r'supports_vision',
    required: false,
    includeIfNull: false,
  )


  final bool? supportsVision;



          // minimum: 1024
          // maximum: 10000000
  @JsonKey(
    
    name: r'context_window',
    required: false,
    includeIfNull: false,
  )


  final int? contextWindow;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpdateUserByokModelRequest &&
      other.displayName == displayName &&
      other.enabled == enabled &&
      other.supportsTools == supportsTools &&
      other.supportsVision == supportsVision &&
      other.contextWindow == contextWindow;

    @override
    int get hashCode =>
        displayName.hashCode +
        enabled.hashCode +
        supportsTools.hashCode +
        supportsVision.hashCode +
        contextWindow.hashCode;

  factory UpdateUserByokModelRequest.fromJson(Map<String, dynamic> json) => _$UpdateUserByokModelRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpdateUserByokModelRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

