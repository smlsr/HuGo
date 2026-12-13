//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_grant.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseGrant {
  /// Returns a new [ShowcaseGrant] instance.
  ShowcaseGrant({

    required  this.kind,

    required  this.ref,
  });

  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



  @JsonKey(
    
    name: r'ref',
    required: true,
    includeIfNull: false,
  )


  final String ref;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseGrant &&
      other.kind == kind &&
      other.ref == ref;

    @override
    int get hashCode =>
        kind.hashCode +
        ref.hashCode;

  factory ShowcaseGrant.fromJson(Map<String, dynamic> json) => _$ShowcaseGrantFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseGrantToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

