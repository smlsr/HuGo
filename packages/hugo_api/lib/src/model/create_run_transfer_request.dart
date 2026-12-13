//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/run_transfer_placement.dart';
import 'package:hugo_api/src/model/run_transfer_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_run_transfer_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateRunTransferRequest {
  /// Returns a new [CreateRunTransferRequest] instance.
  CreateRunTransferRequest({

    required  this.targetPlacement,

     this.targetDeviceId,

    required  this.mode,

     this.reason,

     this.includeWorkspace,

     this.includeKv,

     this.pinPlacement,
  });

  @JsonKey(
    
    name: r'target_placement',
    required: true,
    includeIfNull: false,
  )


  final RunTransferPlacement targetPlacement;



      /// Optional explicit target device.
  @JsonKey(
    
    name: r'target_device_id',
    required: false,
    includeIfNull: false,
  )


  final String? targetDeviceId;



  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final RunTransferMode mode;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'include_workspace',
    required: false,
    includeIfNull: false,
  )


  final bool? includeWorkspace;



  @JsonKey(
    
    name: r'include_kv',
    required: false,
    includeIfNull: false,
  )


  final bool? includeKv;



  @JsonKey(
    
    name: r'pin_placement',
    required: false,
    includeIfNull: false,
  )


  final bool? pinPlacement;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateRunTransferRequest &&
      other.targetPlacement == targetPlacement &&
      other.targetDeviceId == targetDeviceId &&
      other.mode == mode &&
      other.reason == reason &&
      other.includeWorkspace == includeWorkspace &&
      other.includeKv == includeKv &&
      other.pinPlacement == pinPlacement;

    @override
    int get hashCode =>
        targetPlacement.hashCode +
        targetDeviceId.hashCode +
        mode.hashCode +
        reason.hashCode +
        includeWorkspace.hashCode +
        includeKv.hashCode +
        pinPlacement.hashCode;

  factory CreateRunTransferRequest.fromJson(Map<String, dynamic> json) => _$CreateRunTransferRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateRunTransferRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

