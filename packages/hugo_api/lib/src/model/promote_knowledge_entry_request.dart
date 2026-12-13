//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/knowledge_layer.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'promote_knowledge_entry_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromoteKnowledgeEntryRequest {
  /// Returns a new [PromoteKnowledgeEntryRequest] instance.
  PromoteKnowledgeEntryRequest({

     this.targetLayer,

     this.targetScopeId,
  });

  @JsonKey(
    
    name: r'target_layer',
    required: false,
    includeIfNull: false,
  )


  final KnowledgeLayer? targetLayer;



  @JsonKey(
    
    name: r'target_scope_id',
    required: false,
    includeIfNull: false,
  )


  final String? targetScopeId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromoteKnowledgeEntryRequest &&
      other.targetLayer == targetLayer &&
      other.targetScopeId == targetScopeId;

    @override
    int get hashCode =>
        targetLayer.hashCode +
        targetScopeId.hashCode;

  factory PromoteKnowledgeEntryRequest.fromJson(Map<String, dynamic> json) => _$PromoteKnowledgeEntryRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PromoteKnowledgeEntryRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

