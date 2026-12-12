//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/mcp_gateway.dart';
import 'package:hugo_api/src/model/mcp_gateway_request.dart';
import 'package:hugo_api/src/model/problem.dart';

class McpgatewayApi {

  final Dio _dio;

  const McpgatewayApi(this._dio);

  /// Mcp gateway
  /// Streamable HTTP MCP JSON-RPC 2.0 gateway endpoint for account-level shared MCP server connections (&#x60;runs_on: gateway&#x60;) and CR-007 managed cloud Browser MCP backends (&#x60;browserbase-mcp&#x60;, &#x60;kernel-mcp&#x60;, &#x60;custom-mcp-browser&#x60; with &#x60;runs_on: gateway&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: mcp_gateway, act: use}&#x60;)   in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Unauthenticated callers receive &#x60;401 invalid_credentials&#x60;; callers   addressing another tenant&#39;s account or server receive &#x60;404 not_found&#x60;   with an audit row omitting the target name; visible but unpermitted   callers receive &#x60;403 forbidden&#x60;. - Multiplexes the caller&#39;s enabled &#x60;runs_on: gateway&#x60; MCP servers and   cloud Browser MCP backends under &#x60;&lt;server&gt;__&lt;tool&gt;&#x60; namespacing so host   and companion devices share one cloud OAuth/BYOK connection without a   second sign-in, leaving direct-mode servers (&#x60;runs_on: host&#x60;,   &#x60;computer&#x60;, &#x60;cloud&#x60;) untouched. - OAuth tokens are KMS envelope-encrypted in &#x60;mcp_gateway_connections&#x60;   with single-flight refresh; CR-007 provider credentials (KMS-decrypted   BYOK keys or platform secrets) are injected strictly server-side and   scrubbed from responses, errors, and logs. - Enforces SSRF private-IP and metadata egress blocking on remote and   &#x60;custom-mcp-browser&#x60; endpoints. 
  ///
  /// Parameters:
  /// * [mcpGatewayRequest] 
  /// * [idempotencyKey] 
  /// * [mcpSessionId] - Optional Streamable HTTP MCP gateway session identifier reused across requests from the caller's device.
  /// * [xHugoDeviceId] - Optional caller device identifier (host or companion) sharing the account's cloud MCP gateway sessions.
  /// * [xHugoBotId] - Optional bot identifier used to scope `bot:<id>` MCP server visibility and explicit `bot_grants` checks.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [McpGateway] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<McpGateway>> mcpGateway({ 
    required McpGatewayRequest mcpGatewayRequest,
    String? idempotencyKey,
    String? mcpSessionId,
    String? xHugoDeviceId,
    String? xHugoBotId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/mcp/gateway';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (mcpSessionId != null) r'Mcp-Session-Id': mcpSessionId,
        if (xHugoDeviceId != null) r'X-Hugo-Device-Id': xHugoDeviceId,
        if (xHugoBotId != null) r'X-Hugo-Bot-Id': xHugoBotId,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(mcpGatewayRequest);

    } catch(error, stackTrace) {
      throw DioException(
         requestOptions: _options.compose(
          _dio.options,
          _path,
        ),
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    final _response = await _dio.request<Object>(
      _path,
      data: _bodyData,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    McpGateway? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<McpGateway, McpGateway>(rawData, 'McpGateway', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<McpGateway>(
      data: _responseData,
      headers: _response.headers,
      isRedirect: _response.isRedirect,
      requestOptions: _response.requestOptions,
      redirects: _response.redirects,
      statusCode: _response.statusCode,
      statusMessage: _response.statusMessage,
      extra: _response.extra,
    );
  }

}
