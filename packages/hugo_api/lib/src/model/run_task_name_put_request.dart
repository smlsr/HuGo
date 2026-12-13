//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_task_name_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunTaskNamePutRequest {
  /// Returns a new [RunTaskNamePutRequest] instance.
  RunTaskNamePutRequest({

    required  this.taskName,

     this.taskSlug,
  });

  @JsonKey(
    
    name: r'task_name',
    required: true,
    includeIfNull: false,
  )


  final String taskName;



  @JsonKey(
    
    name: r'task_slug',
    required: false,
    includeIfNull: false,
  )


  final String? taskSlug;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunTaskNamePutRequest &&
      other.taskName == taskName &&
      other.taskSlug == taskSlug;

    @override
    int get hashCode =>
        taskName.hashCode +
        taskSlug.hashCode;

  factory RunTaskNamePutRequest.fromJson(Map<String, dynamic> json) => _$RunTaskNamePutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RunTaskNamePutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

