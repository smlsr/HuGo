//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/add_attachment_request.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_routine_attachments_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutRoutineAttachmentsRequest {
  /// Returns a new [PutRoutineAttachmentsRequest] instance.
  PutRoutineAttachmentsRequest({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<AddAttachmentRequest> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutRoutineAttachmentsRequest &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory PutRoutineAttachmentsRequest.fromJson(Map<String, dynamic> json) => _$PutRoutineAttachmentsRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutRoutineAttachmentsRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

