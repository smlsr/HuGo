//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer_file_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ComputerFileEntry {
  /// Returns a new [ComputerFileEntry] instance.
  ComputerFileEntry({

    required  this.path,

    required  this.name,

    required  this.isDir,

    required  this.size,

    required  this.mode,

    required  this.modTime,
  });

      /// Path relative to `/home/hugo` (POSIX forward-slash form).
  @JsonKey(
    
    name: r'path',
    required: true,
    includeIfNull: false,
  )


  final String path;



      /// Base entry name.
  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



      /// True when the entry is a directory.
  @JsonKey(
    
    name: r'is_dir',
    required: true,
    includeIfNull: false,
  )


  final bool isDir;



      /// File size in bytes.
  @JsonKey(
    
    name: r'size',
    required: true,
    includeIfNull: false,
  )


  final int size;



      /// POSIX permission bits formatted in octal (e.g. `0644`, `0755`).
  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final String mode;



      /// Last modification timestamp in RFC 3339 UTC format.
  @JsonKey(
    
    name: r'mod_time',
    required: true,
    includeIfNull: false,
  )


  final DateTime modTime;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ComputerFileEntry &&
      other.path == path &&
      other.name == name &&
      other.isDir == isDir &&
      other.size == size &&
      other.mode == mode &&
      other.modTime == modTime;

    @override
    int get hashCode =>
        path.hashCode +
        name.hashCode +
        isDir.hashCode +
        size.hashCode +
        mode.hashCode +
        modTime.hashCode;

  factory ComputerFileEntry.fromJson(Map<String, dynamic> json) => _$ComputerFileEntryFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerFileEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

