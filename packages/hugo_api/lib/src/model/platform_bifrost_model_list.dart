//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_bifrost_model.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_model_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostModelList {
  /// Returns a new [PlatformBifrostModelList] instance.
  PlatformBifrostModelList({

    required  this.items,

    required  this.enabledModels,

    required  this.revision,

     this.updatedBy,

     this.updatedAt,

     this.auditId,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformBifrostModel> items;



  @JsonKey(
    
    name: r'enabled_models',
    required: true,
    includeIfNull: false,
  )


  final List<String> enabledModels;



  @JsonKey(
    
    name: r'revision',
    required: true,
    includeIfNull: false,
  )


  final String revision;



  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostModelList &&
      other.items == items &&
      other.enabledModels == enabledModels &&
      other.revision == revision &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        items.hashCode +
        enabledModels.hashCode +
        revision.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode +
        auditId.hashCode;

  factory PlatformBifrostModelList.fromJson(Map<String, dynamic> json) => _$PlatformBifrostModelListFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostModelListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

