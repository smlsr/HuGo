//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/webhook_endpoint.dart';

class HooksApi {

  final Dio _dio;

  const HooksApi(this._dio);

  /// Get routine webhook
  /// Returns the tenant-scoped incoming webhook endpoint metadata for a routine (&#x60;id&#x60;, &#x60;routine_id&#x60;, &#x60;url&#x60;, &#x60;signature_header&#x60;, &#x60;created_at&#x60;). The signing secret and stored secret hash are never returned on read.  Enforced by Casbin (&#x60;x-authz: {obj: routine, act: read}&#x60;). Cross-tenant or unknown routines always return &#x60;404 not_found&#x60; without leaking existence. 
  ///
  /// Parameters:
  /// * [routineId] - Routine ULID whose webhook endpoint metadata is requested.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [WebhookEndpoint] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<WebhookEndpoint>> getRoutineWebhook({ 
    required String routineId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/routines/{routineId}/webhook'.replaceAll('{' r'routineId' '}', Uri.encodeComponent(routineId.toString()),);
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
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
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    WebhookEndpoint? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<WebhookEndpoint, WebhookEndpoint>(rawData, 'WebhookEndpoint', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<WebhookEndpoint>(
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

  /// Receive inbound email
  /// Accepts an inbound email provider webhook authenticated through &#x60;ports.InboundMailVerifier&#x60;, maps the recipient address to a tenant bot, stores the email payload and all attachments as content-addressed blobs, persists an &#x60;inbound_emails&#x60; row, and dispatches matching &#x60;email&#x60;-triggered routines with the email marked and wrapped as untrusted input (&#x60;F2&#x60;).  - Invalid or missing provider signatures return &#x60;401 bad_signature&#x60; and   store nothing. - Payloads over 1 MiB return &#x60;413 payload_too_large&#x60; and store nothing. - Replayed deliveries with the same &#x60;Idempotency-Key&#x60;, &#x60;message_id&#x60;, or   body hash return &#x60;200 OK&#x60; with &#x60;duplicate: true&#x60; and &#x60;dispatched: false&#x60;. 
  ///
  /// Parameters:
  /// * [requestBody] - Provider-encoded inbound email payload verified through `ports.InboundMailVerifier`.
  /// * [idempotencyKey] 
  /// * [xHugoSignature] - Mail provider HMAC-SHA256 signature over the raw request body (`sha256=<lowercase hex>`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [WebhookEndpoint] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<WebhookEndpoint>> receiveInboundEmail({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoSignature,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inbound-email';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoSignature != null) r'X-Hugo-Signature': xHugoSignature,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(requestBody);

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

    WebhookEndpoint? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<WebhookEndpoint, WebhookEndpoint>(rawData, 'WebhookEndpoint', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<WebhookEndpoint>(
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

  /// Receive webhook
  /// Accepts an external webhook POST authenticated by &#x60;X-Hugo-Signature: sha256&#x3D;&lt;hmac-sha256&gt;&#x60; over the raw request body (max 1 MiB).  - Invalid or missing signatures return &#x60;401 bad_signature&#x60;, store nothing,   and are rate limited per endpoint. - Payloads over 1 MiB return &#x60;413 payload_too_large&#x60; and store nothing. - Valid deliveries store the raw body in content-addressed blob storage,   derive &#x60;event_id&#x60; from &#x60;Idempotency-Key&#x60; (or &#x60;X-Hugo-Delivery&#x60; / body   SHA-256 hash), claim a deterministic &#x60;fire_id&#x60;, and dispatch one routine   run with the payload wrapped and marked as untrusted input (&#x60;F2&#x60;). - Replayed deliveries with the same &#x60;event_id&#x60; return &#x60;200 OK&#x60; with   &#x60;duplicate: true&#x60; and &#x60;dispatched: false&#x60; without dispatching a second run. 
  ///
  /// Parameters:
  /// * [endpointId] - Webhook endpoint ULID.
  /// * [requestBody] - External webhook event payload (maximum 1 MiB raw body).
  /// * [idempotencyKey] 
  /// * [xHugoSignature] - HMAC-SHA256 signature of the raw request body (`sha256=<lowercase hex>`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [WebhookEndpoint] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<WebhookEndpoint>> receiveWebhook({ 
    required String endpointId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoSignature,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/hooks/{endpointId}'.replaceAll('{' r'endpointId' '}', Uri.encodeComponent(endpointId.toString()),);
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoSignature != null) r'X-Hugo-Signature': xHugoSignature,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(requestBody);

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

    WebhookEndpoint? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<WebhookEndpoint, WebhookEndpoint>(rawData, 'WebhookEndpoint', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<WebhookEndpoint>(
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

  /// Rotate routine webhook
  /// Creates or rotates the per-endpoint HMAC-SHA256 signing secret for a routine&#39;s incoming webhook endpoint. Returns the newly generated plaintext &#x60;secret&#x60; once only in the response body while storing an encrypted, integrity-hashed secret in &#x60;webhook_endpoints&#x60;. Any prior secret is immediately invalidated.  Enforced by Casbin (&#x60;x-authz: {obj: routine, act: write}&#x60;). Cross-tenant or unknown routines always return &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [routineId] - Routine ULID whose webhook endpoint secret should be created or rotated.
  /// * [requestBody] - Empty JSON object (`{}`) confirming rotation.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [WebhookEndpoint] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<WebhookEndpoint>> rotateRoutineWebhook({ 
    required String routineId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/routines/{routineId}/webhook:rotate'.replaceAll('{' r'routineId' '}', Uri.encodeComponent(routineId.toString()),);
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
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
      _bodyData = jsonEncode(requestBody);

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

    WebhookEndpoint? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<WebhookEndpoint, WebhookEndpoint>(rawData, 'WebhookEndpoint', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<WebhookEndpoint>(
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
