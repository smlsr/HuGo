//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/inference_routing_plane.dart';
import 'package:hugo_api/src/model/inference_tier_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'tiered_selectable_model.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TieredSelectableModel {
  /// Returns a new [TieredSelectableModel] instance.
  TieredSelectableModel({

    required  this.modelRef,

    required  this.displayName,

    required  this.provider,

    required  this.providerDisplayName,

    required  this.tier,

    required  this.routingPlane,

    required  this.credentialOwner,

     this.keyId,

     this.keyLabel,

    required  this.enabled,

    required  this.supportsTools,

    required  this.supportsVision,

    required  this.contextWindow,
  });

  @JsonKey(
    
    name: r'model_ref',
    required: true,
    includeIfNull: false,
  )


  final String modelRef;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final String provider;



  @JsonKey(
    
    name: r'provider_display_name',
    required: true,
    includeIfNull: false,
  )


  final String providerDisplayName;



  @JsonKey(
    
    name: r'tier',
    required: true,
    includeIfNull: false,
  )


  final InferenceTierKind tier;



  @JsonKey(
    
    name: r'routing_plane',
    required: true,
    includeIfNull: false,
  )


  final InferenceRoutingPlane routingPlane;



  @JsonKey(
    
    name: r'credential_owner',
    required: true,
    includeIfNull: false,
  )


  final TieredSelectableModelCredentialOwnerEnum credentialOwner;



  @JsonKey(
    
    name: r'key_id',
    required: false,
    includeIfNull: false,
  )


  final String? keyId;



  @JsonKey(
    
    name: r'key_label',
    required: false,
    includeIfNull: false,
  )


  final String? keyLabel;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is TieredSelectableModel &&
      other.modelRef == modelRef &&
      other.displayName == displayName &&
      other.provider == provider &&
      other.providerDisplayName == providerDisplayName &&
      other.tier == tier &&
      other.routingPlane == routingPlane &&
      other.credentialOwner == credentialOwner &&
      other.keyId == keyId &&
      other.keyLabel == keyLabel &&
      other.enabled == enabled &&
      other.supportsTools == supportsTools &&
      other.supportsVision == supportsVision &&
      other.contextWindow == contextWindow;

    @override
    int get hashCode =>
        modelRef.hashCode +
        displayName.hashCode +
        provider.hashCode +
        providerDisplayName.hashCode +
        tier.hashCode +
        routingPlane.hashCode +
        credentialOwner.hashCode +
        keyId.hashCode +
        keyLabel.hashCode +
        enabled.hashCode +
        supportsTools.hashCode +
        supportsVision.hashCode +
        contextWindow.hashCode;

  factory TieredSelectableModel.fromJson(Map<String, dynamic> json) => _$TieredSelectableModelFromJson(json);

  Map<String, dynamic> toJson() => _$TieredSelectableModelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TieredSelectableModelCredentialOwnerEnum {
@JsonValue(r'platform')
platform(r'platform'),
@JsonValue(r'org_token')
orgToken(r'org_token'),
@JsonValue(r'team_byok')
teamByok(r'team_byok'),
@JsonValue(r'user_byok')
userByok(r'user_byok');

const TieredSelectableModelCredentialOwnerEnum(this.value);

final String value;

@override
String toString() => value;
}


