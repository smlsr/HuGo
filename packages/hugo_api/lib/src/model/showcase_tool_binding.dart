//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_tool_binding.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseToolBinding {
  /// Returns a new [ShowcaseToolBinding] instance.
  ShowcaseToolBinding({

    required  this.name,

     this.integration,

    required  this.tool,

    required  this.builtin,

    required  this.kind,

    required  this.readOnly,

    required  this.catalogAsk,

    required  this.purpose,
  });

      /// Registered tool name (`<integration>__<tool>` for connector tools).
  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'integration',
    required: false,
    includeIfNull: false,
  )


  final String? integration;



  @JsonKey(
    
    name: r'tool',
    required: true,
    includeIfNull: false,
  )


  final String tool;



  @JsonKey(
    
    name: r'builtin',
    required: true,
    includeIfNull: false,
  )


  final bool builtin;



      /// Policy action kind (never weaker than the catalog or the classifier).
  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'read_only',
    required: true,
    includeIfNull: false,
  )


  final bool readOnly;



      /// True when the integration catalog defaults the tool to `ask`.
  @JsonKey(
    
    name: r'catalog_ask',
    required: true,
    includeIfNull: false,
  )


  final bool catalogAsk;



  @JsonKey(
    
    name: r'purpose',
    required: true,
    includeIfNull: false,
  )


  final String purpose;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseToolBinding &&
      other.name == name &&
      other.integration == integration &&
      other.tool == tool &&
      other.builtin == builtin &&
      other.kind == kind &&
      other.readOnly == readOnly &&
      other.catalogAsk == catalogAsk &&
      other.purpose == purpose;

    @override
    int get hashCode =>
        name.hashCode +
        integration.hashCode +
        tool.hashCode +
        builtin.hashCode +
        kind.hashCode +
        readOnly.hashCode +
        catalogAsk.hashCode +
        purpose.hashCode;

  factory ShowcaseToolBinding.fromJson(Map<String, dynamic> json) => _$ShowcaseToolBindingFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseToolBindingToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

