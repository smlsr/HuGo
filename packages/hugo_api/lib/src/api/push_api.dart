//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/push_token.dart';
import 'package:hugo_api/src/model/register_push_token_request.dart';

class PushApi {

  final Dio _dio;

  const PushApi(this._dio);

  /// Delete push token
  /// Deletes a registered push notification token belonging to the authenticated caller in their active tenant account.  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: self, act: write}&#x60;)   in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Addressing a token belonging to another tenant account (or another user)   returns &#x60;404 not_found&#x60; with zero existence leak and records a cross-tenant   refusal audit row omitting the target name. - Supports &#x60;Idempotency-Key&#x60; for safe retry replay. 
  ///
  /// Parameters:
  /// * [tokenId] - Push token record ULID to delete.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deletePushToken({ 
    required String tokenId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/push/tokens/{tokenId}'.replaceAll('{' r'tokenId' '}', Uri.encodeComponent(tokenId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

  /// Register push token
  /// Registers a device push notification token (&#x60;apns&#x60;, &#x60;fcm&#x60;, or &#x60;web&#x60;) for the authenticated caller in their active tenant account (&#x60;push_tokens&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: self, act: write}&#x60;)   in domain &#x60;acct:&lt;account_id&gt;&#x60;. - The secret &#x60;token&#x60; value is write-only: it is stored in &#x60;push_tokens&#x60;,   never returned in &#x60;PushToken&#x60;, and never logged or written to command or   event logs. - Re-registering the same token for the same &#x60;(account_id, user_id)&#x60; is   idempotent and returns the existing record; &#x60;Idempotency-Key&#x60; replays   the first non-5xx response for 24 hours. - When &#x60;device_id&#x60; is supplied, the cloud persists the token and enqueues   a durable &#x60;push.token.register&#x60; command for the paired bot device so   offline bots sync on reconnect. 
  ///
  /// Parameters:
  /// * [registerPushTokenRequest] - Push notification platform and device registration token.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PushToken] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PushToken>> registerPushToken({ 
    required RegisterPushTokenRequest registerPushTokenRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/push/tokens';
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
      _bodyData = jsonEncode(registerPushTokenRequest);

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

    PushToken? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PushToken, PushToken>(rawData, 'PushToken', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PushToken>(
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
