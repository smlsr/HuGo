//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_model.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostModel {
  /// Returns a new [PlatformBifrostModel] instance.
  PlatformBifrostModel({

    required  this.modelId,

    required  this.displayName,

    required  this.provider,

    required  this.providerDisplayName,

     this.upstreamModel,

     this.contextWindow,

     this.supportsTools,

     this.supportsVision,

    required  this.enabledInRouter,

    required  this.catalogEnabled,
  });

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
    
    name: r'upstream_model',
    required: false,
    includeIfNull: false,
  )


  final String? upstreamModel;



  @JsonKey(
    
    name: r'context_window',
    required: false,
    includeIfNull: false,
  )


  final int? contextWindow;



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



  @JsonKey(
    
    name: r'enabled_in_router',
    required: true,
    includeIfNull: false,
  )


  final bool enabledInRouter;



  @JsonKey(
    
    name: r'catalog_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool catalogEnabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostModel &&
      other.modelId == modelId &&
      other.displayName == displayName &&
      other.provider == provider &&
      other.providerDisplayName == providerDisplayName &&
      other.upstreamModel == upstreamModel &&
      other.contextWindow == contextWindow &&
      other.supportsTools == supportsTools &&
      other.supportsVision == supportsVision &&
      other.enabledInRouter == enabledInRouter &&
      other.catalogEnabled == catalogEnabled;

    @override
    int get hashCode =>
        modelId.hashCode +
        displayName.hashCode +
        provider.hashCode +
        providerDisplayName.hashCode +
        upstreamModel.hashCode +
        contextWindow.hashCode +
        supportsTools.hashCode +
        supportsVision.hashCode +
        enabledInRouter.hashCode +
        catalogEnabled.hashCode;

  factory PlatformBifrostModel.fromJson(Map<String, dynamic> json) => _$PlatformBifrostModelFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostModelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

