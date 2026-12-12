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

    required  this.botId,

    required  this.path,

    required  this.content,

    required  this.rev,

    required  this.updatedAt,
  });

      /// Bot ULID owning this memory file (or account ULID for account-wide shared memory).
  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



      /// Canonical slash-separated relative Markdown memory path (`MEMORY.md`, `SOUL.md`, `memory/_*.md`, or `shared/MEMORY.md`).
  @JsonKey(
    
    name: r'path',
    required: true,
    includeIfNull: false,
  )


  final String path;



      /// Secret-scrubbed Markdown content of the memory file.
  @JsonKey(
    
    name: r'content',
    required: true,
    includeIfNull: false,
  )


  final String content;



      /// Monotonic optimistic-concurrency revision counter (0 when the file does not yet exist or was removed by undo).
  @JsonKey(
    
    name: r'rev',
    required: true,
    includeIfNull: false,
  )


  final int rev;



      /// UTC RFC 3339 timestamp of the last recorded revision.
  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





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

