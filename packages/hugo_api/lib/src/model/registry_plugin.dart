//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'registry_plugin.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RegistryPlugin {
  /// Returns a new [RegistryPlugin] instance.
  RegistryPlugin({

     this.name,

     this.publisherId,

     this.description,

     this.keywords,

     this.listing,
  });

  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'publisher_id',
    required: false,
    includeIfNull: false,
  )


  final String? publisherId;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'keywords',
    required: false,
    includeIfNull: false,
  )


  final Object? keywords;



  @JsonKey(
    
    name: r'listing',
    required: false,
    includeIfNull: false,
  )


  final String? listing;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RegistryPlugin &&
      other.name == name &&
      other.publisherId == publisherId &&
      other.description == description &&
      other.keywords == keywords &&
      other.listing == listing;

    @override
    int get hashCode =>
        name.hashCode +
        publisherId.hashCode +
        description.hashCode +
        (keywords == null ? 0 : keywords.hashCode) +
        listing.hashCode;

  factory RegistryPlugin.fromJson(Map<String, dynamic> json) => _$RegistryPluginFromJson(json);

  Map<String, dynamic> toJson() => _$RegistryPluginToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

