//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'write_computer_file_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class WriteComputerFileRequest {
  /// Returns a new [WriteComputerFileRequest] instance.
  WriteComputerFileRequest({

     this.path,

     this.content,

     this.encoding,

     this.mode,

     this.createParents,
  });

      /// Destination path relative to `/home/hugo` (path traversal and symlink escapes are rejected).
  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



      /// File contents encoded according to `encoding`.
  @JsonKey(
    
    name: r'content',
    required: false,
    includeIfNull: false,
  )


  final String? content;



      /// Encoding of `content` (`utf8` by default, or `base64`).
  @JsonKey(
    
    name: r'encoding',
    required: false,
    includeIfNull: false,
  )


  final WriteComputerFileRequestEncodingEnum? encoding;



      /// Optional POSIX permission mode in octal (e.g. `0644`); defaults to `0644`.
  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final String? mode;



      /// When true, creates missing parent directories under `/home/hugo`.
  @JsonKey(
    
    name: r'create_parents',
    required: false,
    includeIfNull: false,
  )


  final bool? createParents;





    @override
    bool operator ==(Object other) => identical(this, other) || other is WriteComputerFileRequest &&
      other.path == path &&
      other.content == content &&
      other.encoding == encoding &&
      other.mode == mode &&
      other.createParents == createParents;

    @override
    int get hashCode =>
        path.hashCode +
        content.hashCode +
        encoding.hashCode +
        mode.hashCode +
        createParents.hashCode;

  factory WriteComputerFileRequest.fromJson(Map<String, dynamic> json) => _$WriteComputerFileRequestFromJson(json);

  Map<String, dynamic> toJson() => _$WriteComputerFileRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Encoding of `content` (`utf8` by default, or `base64`).
enum WriteComputerFileRequestEncodingEnum {
@JsonValue(r'utf8')
utf8(r'utf8'),
@JsonValue(r'base64')
base64(r'base64');

const WriteComputerFileRequestEncodingEnum(this.value);

final String value;

@override
String toString() => value;
}


