//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/open_tunnel426_response.dart';
import 'package:hugo_api/src/model/problem.dart';

class TunnelApi {

  final Dio _dio;

  const TunnelApi(this._dio);

  /// Open tunnel
  /// Upgrades an authenticated paired &#x60;hugod&#x60; device connection to the &#x60;hugo.tunnel.v1&#x60; WebSocket subprotocol and multiplexes bidirectional yamux streams (cloud &#x3D; yamux client, bot &#x3D; yamux server; 20 s keepalive; 256 concurrent streams max; 16 MB request body limit).  - Plain HTTP requests without WebSocket upgrade headers receive &#x60;400 Bad   Request&#x60; (&#x60;application/problem+json&#x60;, &#x60;code: invalid_request&#x60;). - Immediately after &#x60;101 Switching Protocols&#x60;, the hub sends a 32-byte   random nonce challenge and verifies the device&#39;s Ed25519 signature over   &#x60;nonce || device_id || server_name&#x60; via &#x60;internal/auth/devices&#x60;. - Invalid signatures, unknown devices, handshake timeouts, missing   subprotocol, or revoked devices are closed with WebSocket close code   &#x60;4401&#x60; without registering a session. - Live revocation (&#x60;device.revoked&#x60; bus event) immediately evicts the   active session with WebSocket close code &#x60;4401&#x60;. - When client version policy enforcement (&#x60;CAP-UPDATE-GATE&#x60;) is active,   outdated or malformed client versions are rejected fail-closed with   HTTP &#x60;426 Upgrade Required&#x60; (&#x60;code: HUGO_FORCE_UPDATE_REQUIRED&#x60;) before   upgrade or closed with WebSocket close code &#x60;4426&#x60; during handshake or   policy update eviction. 
  ///
  /// Parameters:
  /// * [secWebSocketProtocol] - Requested WebSocket subprotocol (`hugo.tunnel.v1`).
  /// * [xHugoClientVersion] - Optional 5-part client build version evaluated by the CR-009 update gate before upgrade.
  /// * [xHugoPlatform] - Optional client platform identifier (`hugod`, `macos`, `windows`, `linux`, `ios`, `android`, `web`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> openTunnel({ 
    String? secWebSocketProtocol,
    String? xHugoClientVersion,
    String? xHugoPlatform,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/tunnel';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        if (secWebSocketProtocol != null) r'Sec-WebSocket-Protocol': secWebSocketProtocol,
        if (xHugoClientVersion != null) r'X-Hugo-Client-Version': xHugoClientVersion,
        if (xHugoPlatform != null) r'X-Hugo-Platform': xHugoPlatform,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    return _response;
  }

}
