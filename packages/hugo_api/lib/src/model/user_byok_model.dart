//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/byok_provider.dart';
import 'package:hugo_api/src/model/inference_routing_plane.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'user_byok_model.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UserByokModel {
  /// Returns a new [UserByokModel] instance.
  UserByokModel({

    required  this.id,

    required  this.accountId,

    required  this.userId,

    required  this.keyId,

    required  this.keyLabel,

    required  this.provider,

    required  this.providerDisplayName,

    required  this.modelId,

    required  this.displayName,

    required  this.modelRef,

    required  this.routingPlane,

    required  this.enabled,

    required  this.supportsTools,

    required  this.supportsVision,

    required  this.contextWindow,

    required  this.createdAt,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



  @JsonKey(
    
    name: r'key_id',
    required: true,
    includeIfNull: false,
  )


  final String keyId;



  @JsonKey(
    
    name: r'key_label',
    required: true,
    includeIfNull: false,
  )


  final String keyLabel;



  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final ByokProvider provider;



  @JsonKey(
    
    name: r'provider_display_name',
    required: true,
    includeIfNull: false,
  )


  final String providerDisplayName;



  @JsonKey(
    
    name: r'model_id',
    required: true,
    includeIfNull: false,
  )


  final String modelId;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'model_ref',
    required: true,
    includeIfNull: false,
  )


  final String modelRef;



  @JsonKey(
    
    name: r'routing_plane',
    required: true,
    includeIfNull: false,
  )


  final InferenceRoutingPlane routingPlane;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'supports_tools',
    required: true,
    includeIfNull: false,
  )


  final bool supportsTools;



  @JsonKey(
    
    name: r'supports_vision',
    required: true,
    includeIfNull: false,
  )


  final bool supportsVision;



  @JsonKey(
    
    name: r'context_window',
    required: true,
    includeIfNull: false,
  )


  final int contextWindow;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UserByokModel &&
      other.id == id &&
      other.accountId == accountId &&
      other.userId == userId &&
      other.keyId == keyId &&
      other.keyLabel == keyLabel &&
      other.provider == provider &&
      other.providerDisplayName == providerDisplayName &&
      other.modelId == modelId &&
      other.displayName == displayName &&
      other.modelRef == modelRef &&
      other.routingPlane == routingPlane &&
      other.enabled == enabled &&
      other.supportsTools == supportsTools &&
      other.supportsVision == supportsVision &&
      other.contextWindow == contextWindow &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        userId.hashCode +
        keyId.hashCode +
        keyLabel.hashCode +
        provider.hashCode +
        providerDisplayName.hashCode +
        modelId.hashCode +
        displayName.hashCode +
        modelRef.hashCode +
        routingPlane.hashCode +
        enabled.hashCode +
        supportsTools.hashCode +
        supportsVision.hashCode +
        contextWindow.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory UserByokModel.fromJson(Map<String, dynamic> json) => _$UserByokModelFromJson(json);

  Map<String, dynamic> toJson() => _$UserByokModelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

