//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_corpus_info.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicCorpusInfo {
  /// Returns a new [PublicCorpusInfo] instance.
  PublicCorpusInfo({

    required  this.computerImageVersion,

    required  this.pluginsBundleHash,

    required  this.schemaVersion,

    required  this.builtAt,
  });

  @JsonKey(
    
    name: r'computerImageVersion',
    required: true,
    includeIfNull: false,
  )


  final String computerImageVersion;



  @JsonKey(
    
    name: r'pluginsBundleHash',
    required: true,
    includeIfNull: false,
  )


  final String pluginsBundleHash;



  @JsonKey(
    
    name: r'schemaVersion',
    required: true,
    includeIfNull: false,
  )


  final String schemaVersion;



  @JsonKey(
    
    name: r'builtAt',
    required: true,
    includeIfNull: false,
  )


  final String builtAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicCorpusInfo &&
      other.computerImageVersion == computerImageVersion &&
      other.pluginsBundleHash == pluginsBundleHash &&
      other.schemaVersion == schemaVersion &&
      other.builtAt == builtAt;

    @override
    int get hashCode =>
        computerImageVersion.hashCode +
        pluginsBundleHash.hashCode +
        schemaVersion.hashCode +
        builtAt.hashCode;

  factory PublicCorpusInfo.fromJson(Map<String, dynamic> json) => _$PublicCorpusInfoFromJson(json);

  Map<String, dynamic> toJson() => _$PublicCorpusInfoToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

