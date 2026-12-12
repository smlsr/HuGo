//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/memory_journal_entry.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_memory_journal200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListMemoryJournal200Response {
  /// Returns a new [ListMemoryJournal200Response] instance.
  ListMemoryJournal200Response({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<MemoryJournalEntry> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListMemoryJournal200Response &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory ListMemoryJournal200Response.fromJson(Map<String, dynamic> json) => _$ListMemoryJournal200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListMemoryJournal200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

