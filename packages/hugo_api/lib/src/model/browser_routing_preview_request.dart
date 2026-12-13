//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'browser_routing_preview_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BrowserRoutingPreviewRequest {
  /// Returns a new [BrowserRoutingPreviewRequest] instance.
  BrowserRoutingPreviewRequest({

    required  this.url,

     this.botId,

     this.runOrigin,

     this.placement,

     this.hostOnline,

     this.preferredBackend,
  });

  @JsonKey(
    
    name: r'url',
    required: true,
    includeIfNull: false,
  )


  final String url;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'run_origin',
    required: false,
    includeIfNull: false,
  )


  final String? runOrigin;



  @JsonKey(
    
    name: r'placement',
    required: false,
    includeIfNull: false,
  )


  final String? placement;



  @JsonKey(
    
    name: r'host_online',
    required: false,
    includeIfNull: false,
  )


  final bool? hostOnline;



  @JsonKey(
    
    name: r'preferred_backend',
    required: false,
    includeIfNull: false,
  )


  final BrowserBackendKind? preferredBackend;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BrowserRoutingPreviewRequest &&
      other.url == url &&
      other.botId == botId &&
      other.runOrigin == runOrigin &&
      other.placement == placement &&
      other.hostOnline == hostOnline &&
      other.preferredBackend == preferredBackend;

    @override
    int get hashCode =>
        url.hashCode +
        botId.hashCode +
        runOrigin.hashCode +
        placement.hashCode +
        hostOnline.hashCode +
        preferredBackend.hashCode;

  factory BrowserRoutingPreviewRequest.fromJson(Map<String, dynamic> json) => _$BrowserRoutingPreviewRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BrowserRoutingPreviewRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

