//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'app_auth_handoff_complete_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AppAuthHandoffCompleteRequest {
  /// Returns a new [AppAuthHandoffCompleteRequest] instance.
  AppAuthHandoffCompleteRequest({

     this.accountId,
  });

      /// Optional explicit tenant account ULID when completing for a chosen workspace.
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AppAuthHandoffCompleteRequest &&
      other.accountId == accountId;

    @override
    int get hashCode =>
        accountId.hashCode;

  factory AppAuthHandoffCompleteRequest.fromJson(Map<String, dynamic> json) => _$AppAuthHandoffCompleteRequestFromJson(json);

  Map<String, dynamic> toJson() => _$AppAuthHandoffCompleteRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

