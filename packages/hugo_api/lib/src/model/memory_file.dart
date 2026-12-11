//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'memory_file.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MemoryFile {
  /// Returns a new [MemoryFile] instance.
  MemoryFile({

     this.botId,

     this.path,

     this.content,

     this.rev,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



  @JsonKey(
    
    name: r'content',
    required: false,
    includeIfNull: false,
  )


  final String? content;



  @JsonKey(
    
    name: r'rev',
    required: false,
    includeIfNull: false,
  )


  final int? rev;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MemoryFile &&
      other.botId == botId &&
      other.path == path &&
      other.content == content &&
      other.rev == rev &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        botId.hashCode +
        path.hashCode +
        content.hashCode +
        rev.hashCode +
        updatedAt.hashCode;

  factory MemoryFile.fromJson(Map<String, dynamic> json) => _$MemoryFileFromJson(json);

  Map<String, dynamic> toJson() => _$MemoryFileToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

