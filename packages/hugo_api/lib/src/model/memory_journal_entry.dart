//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'memory_journal_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MemoryJournalEntry {
  /// Returns a new [MemoryJournalEntry] instance.
  MemoryJournalEntry({

    required  this.id,

    required  this.botId,

    required  this.path,

     this.before,

     this.after,

     this.runId,

    required  this.actor,

    required  this.createdAt,
  });

      /// Monotonic ULID identifying this memory revision journal entry.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Bot ULID owning this memory revision (or account ULID for shared memory).
  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



      /// Canonical slash-separated relative Markdown memory path modified by this revision.
  @JsonKey(
    
    name: r'path',
    required: true,
    includeIfNull: false,
  )


  final String path;



      /// Secret-scrubbed content before the change (omitted when the change created the file).
  @JsonKey(
    
    name: r'before',
    required: false,
    includeIfNull: false,
  )


  final String? before;



      /// Secret-scrubbed content after the change (omitted when an undo removed a newly created file).
  @JsonKey(
    
    name: r'after',
    required: false,
    includeIfNull: false,
  )


  final String? after;



      /// Optional run ULID associated with this memory revision.
  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



      /// Canonical initiator label recorded for the revision (e.g. `person:<user_id>`, `bot:<bot_id>`, `undo:<journal_id>`).
  @JsonKey(
    
    name: r'actor',
    required: true,
    includeIfNull: false,
  )


  final String actor;



      /// UTC RFC 3339 timestamp when this revision was recorded.
  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MemoryJournalEntry &&
      other.id == id &&
      other.botId == botId &&
      other.path == path &&
      other.before == before &&
      other.after == after &&
      other.runId == runId &&
      other.actor == actor &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        path.hashCode +
        before.hashCode +
        after.hashCode +
        runId.hashCode +
        actor.hashCode +
        createdAt.hashCode;

  factory MemoryJournalEntry.fromJson(Map<String, dynamic> json) => _$MemoryJournalEntryFromJson(json);

  Map<String, dynamic> toJson() => _$MemoryJournalEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

