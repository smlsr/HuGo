//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/inference_routing_plane.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_inference_catalog_model.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamInferenceCatalogModel {
  /// Returns a new [TeamInferenceCatalogModel] instance.
  TeamInferenceCatalogModel({

    required  this.modelRef,

    required  this.displayName,

    required  this.provider,

    required  this.providerDisplayName,

    required  this.source_,

    required  this.routingPlane,

    required  this.enabled,

     this.keyId,

     this.keyLabel,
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
    
    name: r'source',
    required: true,
    includeIfNull: false,
  )


  final TeamInferenceCatalogModelSource_Enum source_;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamInferenceCatalogModel &&
      other.modelRef == modelRef &&
      other.displayName == displayName &&
      other.provider == provider &&
      other.providerDisplayName == providerDisplayName &&
      other.source_ == source_ &&
      other.routingPlane == routingPlane &&
      other.enabled == enabled &&
      other.keyId == keyId &&
      other.keyLabel == keyLabel;

    @override
    int get hashCode =>
        modelRef.hashCode +
        displayName.hashCode +
        provider.hashCode +
        providerDisplayName.hashCode +
        source_.hashCode +
        routingPlane.hashCode +
        enabled.hashCode +
        keyId.hashCode +
        keyLabel.hashCode;

  factory TeamInferenceCatalogModel.fromJson(Map<String, dynamic> json) => _$TeamInferenceCatalogModelFromJson(json);

  Map<String, dynamic> toJson() => _$TeamInferenceCatalogModelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamInferenceCatalogModelSource_Enum {
@JsonValue(r'hugo_inference')
hugoInference(r'hugo_inference'),
@JsonValue(r'team_byok')
teamByok(r'team_byok');

const TeamInferenceCatalogModelSource_Enum(this.value);

final String value;

@override
String toString() => value;
}


