//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer_file_content.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ComputerFileContent {
  /// Returns a new [ComputerFileContent] instance.
  ComputerFileContent({

    required  this.computerId,

    required  this.path,

    required  this.encoding,

    required  this.content,

    required  this.size,

     this.offset,

     this.truncated,

    required  this.eof,
  });

      /// Target companion computer identifier.
  @JsonKey(
    
    name: r'computer_id',
    required: true,
    includeIfNull: false,
  )


  final String computerId;



      /// Normalized file path relative to `/home/hugo`.
  @JsonKey(
    
    name: r'path',
    required: true,
    includeIfNull: false,
  )


  final String path;



      /// Content wire encoding (`utf8` for text files, `base64` for binary or requested base64 reads).
  @JsonKey(
    
    name: r'encoding',
    required: true,
    includeIfNull: false,
  )


  final ComputerFileContentEncodingEnum encoding;



      /// File payload encoded per `encoding`.
  @JsonKey(
    
    name: r'content',
    required: true,
    includeIfNull: false,
  )


  final String content;



      /// Total file size in bytes.
  @JsonKey(
    
    name: r'size',
    required: true,
    includeIfNull: false,
  )


  final int size;



      /// Byte offset where reading began.
  @JsonKey(
    
    name: r'offset',
    required: false,
    includeIfNull: false,
  )


  final int? offset;



      /// True when the read stopped at `limit` before reaching EOF.
  @JsonKey(
    
    name: r'truncated',
    required: false,
    includeIfNull: false,
  )


  final bool? truncated;



      /// True when the returned slice reaches the end of the file.
  @JsonKey(
    
    name: r'eof',
    required: true,
    includeIfNull: false,
  )


  final bool eof;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ComputerFileContent &&
      other.computerId == computerId &&
      other.path == path &&
      other.encoding == encoding &&
      other.content == content &&
      other.size == size &&
      other.offset == offset &&
      other.truncated == truncated &&
      other.eof == eof;

    @override
    int get hashCode =>
        computerId.hashCode +
        path.hashCode +
        encoding.hashCode +
        content.hashCode +
        size.hashCode +
        offset.hashCode +
        truncated.hashCode +
        eof.hashCode;

  factory ComputerFileContent.fromJson(Map<String, dynamic> json) => _$ComputerFileContentFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerFileContentToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Content wire encoding (`utf8` for text files, `base64` for binary or requested base64 reads).
enum ComputerFileContentEncodingEnum {
@JsonValue(r'utf8')
utf8(r'utf8'),
@JsonValue(r'base64')
base64(r'base64');

const ComputerFileContentEncodingEnum(this.value);

final String value;

@override
String toString() => value;
}


