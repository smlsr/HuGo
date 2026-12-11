//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'plugin_install.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PluginInstall {
  /// Returns a new [PluginInstall] instance.
  PluginInstall({

     this.name,

     this.version,

     this.digest,

     this.publisher,

     this.signatureOk,

     this.consent,

     this.installedAt,
  });

  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



  @JsonKey(
    
    name: r'digest',
    required: false,
    includeIfNull: false,
  )


  final String? digest;



  @JsonKey(
    
    name: r'publisher',
    required: false,
    includeIfNull: false,
  )


  final String? publisher;



  @JsonKey(
    
    name: r'signature_ok',
    required: false,
    includeIfNull: false,
  )


  final bool? signatureOk;



  @JsonKey(
    
    name: r'consent',
    required: false,
    includeIfNull: false,
  )


  final Object? consent;



  @JsonKey(
    
    name: r'installed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? installedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PluginInstall &&
      other.name == name &&
      other.version == version &&
      other.digest == digest &&
      other.publisher == publisher &&
      other.signatureOk == signatureOk &&
      other.consent == consent &&
      other.installedAt == installedAt;

    @override
    int get hashCode =>
        name.hashCode +
        version.hashCode +
        digest.hashCode +
        publisher.hashCode +
        signatureOk.hashCode +
        (consent == null ? 0 : consent.hashCode) +
        installedAt.hashCode;

  factory PluginInstall.fromJson(Map<String, dynamic> json) => _$PluginInstallFromJson(json);

  Map<String, dynamic> toJson() => _$PluginInstallToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

