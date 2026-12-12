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

      /// Canonical plugin package name (1-64 lowercase letters, digits, dots, or hyphens).
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Installed SemVer 2.0.0 version string.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



      /// Canonical SHA-256 bundle digest (`sha256:<64-hex>`).
  @JsonKey(
    
    name: r'digest',
    required: false,
    includeIfNull: false,
  )


  final String? digest;



      /// Verified publisher handle or identifier when known.
  @JsonKey(
    
    name: r'publisher',
    required: false,
    includeIfNull: false,
  )


  final String? publisher;



      /// True when the bundle's Ed25519 signature verified against a trusted publisher key.
  @JsonKey(
    
    name: r'signature_ok',
    required: false,
    includeIfNull: false,
  )


  final bool? signatureOk;



      /// Human consent record captured at install or update time (bound to `digest` and approved permissions/scripts).
  @JsonKey(
    
    name: r'consent',
    required: false,
    includeIfNull: false,
  )


  final Object? consent;



      /// UTC timestamp when this plugin version was installed or updated.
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

