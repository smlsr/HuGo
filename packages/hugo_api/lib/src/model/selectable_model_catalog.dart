//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/effective_model_policy.dart';
import 'package:hugo_api/src/model/selection_candidate.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'selectable_model_catalog.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SelectableModelCatalog {
  /// Returns a new [SelectableModelCatalog] instance.
  SelectableModelCatalog({

    required  this.items,

    required  this.effectivePolicy,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<SelectionCandidate> items;



  @JsonKey(
    
    name: r'effective_policy',
    required: true,
    includeIfNull: false,
  )


  final EffectiveModelPolicy effectivePolicy;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SelectableModelCatalog &&
      other.items == items &&
      other.effectivePolicy == effectivePolicy;

    @override
    int get hashCode =>
        items.hashCode +
        effectivePolicy.hashCode;

  factory SelectableModelCatalog.fromJson(Map<String, dynamic> json) => _$SelectableModelCatalogFromJson(json);

  Map<String, dynamic> toJson() => _$SelectableModelCatalogToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

