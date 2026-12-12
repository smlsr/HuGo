//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/public_client_release.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_clients_catalog.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicClientsCatalog {
  /// Returns a new [PublicClientsCatalog] instance.
  PublicClientsCatalog({

    required  this.macos,

    required  this.windows,

    required  this.linux,

    required  this.ios,

    required  this.android,

    required  this.extension_,

    required  this.cli,
  });

  @JsonKey(
    
    name: r'macos',
    required: true,
    includeIfNull: false,
  )


  final PublicClientRelease macos;



  @JsonKey(
    
    name: r'windows',
    required: true,
    includeIfNull: false,
  )


  final PublicClientRelease windows;



  @JsonKey(
    
    name: r'linux',
    required: true,
    includeIfNull: false,
  )


  final PublicClientRelease linux;



  @JsonKey(
    
    name: r'ios',
    required: true,
    includeIfNull: false,
  )


  final PublicClientRelease ios;



  @JsonKey(
    
    name: r'android',
    required: true,
    includeIfNull: false,
  )


  final PublicClientRelease android;



  @JsonKey(
    
    name: r'extension',
    required: true,
    includeIfNull: false,
  )


  final PublicClientRelease extension_;



  @JsonKey(
    
    name: r'cli',
    required: true,
    includeIfNull: false,
  )


  final PublicClientRelease cli;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicClientsCatalog &&
      other.macos == macos &&
      other.windows == windows &&
      other.linux == linux &&
      other.ios == ios &&
      other.android == android &&
      other.extension_ == extension_ &&
      other.cli == cli;

    @override
    int get hashCode =>
        macos.hashCode +
        windows.hashCode +
        linux.hashCode +
        ios.hashCode +
        android.hashCode +
        extension_.hashCode +
        cli.hashCode;

  factory PublicClientsCatalog.fromJson(Map<String, dynamic> json) => _$PublicClientsCatalogFromJson(json);

  Map<String, dynamic> toJson() => _$PublicClientsCatalogToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

