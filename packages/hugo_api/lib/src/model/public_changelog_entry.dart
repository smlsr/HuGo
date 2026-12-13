//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/public_client_channel.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_changelog_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicChangelogEntry {
  /// Returns a new [PublicChangelogEntry] instance.
  PublicChangelogEntry({

    required  this.version,

    required  this.date,

    required  this.channel,

    required  this.title,

    required  this.highlights,
  });

  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final String version;



  @JsonKey(
    
    name: r'date',
    required: true,
    includeIfNull: false,
  )


  final String date;



  @JsonKey(
    
    name: r'channel',
    required: true,
    includeIfNull: false,
  )


  final PublicClientChannel channel;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'highlights',
    required: true,
    includeIfNull: false,
  )


  final List<String> highlights;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicChangelogEntry &&
      other.version == version &&
      other.date == date &&
      other.channel == channel &&
      other.title == title &&
      other.highlights == highlights;

    @override
    int get hashCode =>
        version.hashCode +
        date.hashCode +
        channel.hashCode +
        title.hashCode +
        highlights.hashCode;

  factory PublicChangelogEntry.fromJson(Map<String, dynamic> json) => _$PublicChangelogEntryFromJson(json);

  Map<String, dynamic> toJson() => _$PublicChangelogEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

