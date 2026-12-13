//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/channel.dart';
import 'package:hugo_api/src/model/list_channels200_response.dart';
import 'package:hugo_api/src/model/problem.dart';

class ChannelsApi {

  final Dio _dio;

  const ChannelsApi(this._dio);

  /// Create channel
  /// Creates a multi-bot channel in the authenticated caller&#39;s active tenant account and enqueues a durable &#x60;channel.create&#x60; command to the target bot device when available (&#x60;DOMAIN-FLOWS.md&#x60; F4).  Request fields: &#x60;name&#x60; (required, 1..120 chars), optional &#x60;instructions&#x60;, optional &#x60;routing&#x60; (&#x60;auto&#x60; | &#x60;lead&#x60;, default &#x60;auto&#x60;), optional &#x60;lead_bot_id&#x60; (ULID; required when &#x60;routing&#x60; is &#x60;lead&#x60;), and optional &#x60;members&#x60; (&#x60;[{member_kind: \&quot;bot\&quot;|\&quot;user\&quot;, member_id: \&quot;&lt;ULID&gt;\&quot;}]&#x60;, 2..6 bot members when provided). Plaintext secret fields are rejected with &#x60;422&#x60; and a JSON pointer and are never persisted or returned.  - Supports &#x60;Idempotency-Key&#x60; for safe retries. - Enforced by Casbin (&#x60;x-authz: {obj: channel, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Channel] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Channel>> createChannel({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/channels';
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

    Channel? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Channel, Channel>(rawData, 'Channel', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Channel>(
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

  /// Get channel
  /// Fetches a single channel owned by the authenticated caller&#39;s active tenant account from the cloud copy (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by Casbin (&#x60;x-authz: {obj: channel, act: read}&#x60;). - Addressing another tenant&#39;s channel returns &#x60;404 not_found&#x60; with no   existence leak. 
  ///
  /// Parameters:
  /// * [channelId] - Channel ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Channel] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Channel>> getChannel({ 
    required String channelId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/channels/{channelId}'.replaceAll('{' r'channelId' '}', Uri.encodeComponent(channelId.toString()),);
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

    Channel? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Channel, Channel>(rawData, 'Channel', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Channel>(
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

  /// List channels
  /// Returns a cursor-paginated list of channels owned by the authenticated caller&#39;s active tenant account, served from the cloud copy so reads succeed while bot devices are offline (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by Casbin (&#x60;x-authz: {obj: channel, act: read}&#x60;). - Secret and tenant columns are never returned. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListChannels200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListChannels200Response>> listChannels({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/channels';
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

    final _queryParameters = <String, dynamic>{
      if (cursor != null) r'cursor': cursor,
      if (limit != null) r'limit': limit,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListChannels200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListChannels200Response, ListChannels200Response>(rawData, 'ListChannels200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListChannels200Response>(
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

  /// Put channel members
  /// Atomically replaces the membership list of a channel (&#x60;members&#x60;: required array of &#x60;{member_kind: \&quot;bot\&quot;|\&quot;user\&quot;, member_id: \&quot;&lt;ULID&gt;\&quot;}&#x60;, enforcing 2..6 bot members per &#x60;DESIGN.md&#x60; §17 and verifying every referenced bot belongs to the caller&#39;s tenant), bumps &#x60;version&#x60;, and enqueues a durable &#x60;channel.members.put&#x60; command (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Supports &#x60;Idempotency-Key&#x60; for safe retries. - Enforced by Casbin (&#x60;x-authz: {obj: channel, act: write}&#x60;). - Addressing another tenant&#39;s channel or bot returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [channelId] - Channel ULID.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Channel] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Channel>> putChannelMembers({ 
    required String channelId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/channels/{channelId}/members'.replaceAll('{' r'channelId' '}', Uri.encodeComponent(channelId.toString()),);
    final _options = Options(
      method: r'PUT',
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

    Channel? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Channel, Channel>(rawData, 'Channel', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Channel>(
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

  /// Send channel message
  /// Posts a message to a multi-bot channel (&#x60;text&#x60; non-empty string or non-empty &#x60;blocks&#x60; array). Follows &#x60;DOMAIN-FLOWS.md&#x60; F4:  - When the routed bot device is online, forwards the request live through   the device tunnel (&#x60;ports.Forwarder&#x60;) and returns &#x60;200 OK&#x60;. - When the target bot device is offline and a command queue is configured,   persists the message, enqueues a durable &#x60;channel.message.send&#x60; command   (&#x60;ports.Commands&#x60;), and returns &#x60;202 Accepted&#x60; (&#x60;queued: true&#x60;). - When the bot device is offline and no command queue or target device is   available, returns &#x60;503 Service Unavailable&#x60; (&#x60;bot_offline&#x60;). - Supports &#x60;Idempotency-Key&#x60; for safe retries. - Enforced by Casbin (&#x60;x-authz: {obj: channel, act: write}&#x60;). - Addressing another tenant&#39;s channel returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [channelId] - Channel ULID.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Channel] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Channel>> sendChannelMessage({ 
    required String channelId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/channels/{channelId}/messages'.replaceAll('{' r'channelId' '}', Uri.encodeComponent(channelId.toString()),);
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

    Channel? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Channel, Channel>(rawData, 'Channel', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Channel>(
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

  /// Update channel
  /// Updates mutable configuration fields (&#x60;name&#x60;, &#x60;instructions&#x60;, &#x60;routing&#x60;, &#x60;lead_bot_id&#x60;) on an existing channel using optimistic-concurrency versioning (&#x60;version&#x60; mismatch returns &#x60;409 conflict&#x60;), persists to the cloud copy, and enqueues a durable &#x60;channel.update&#x60; command for the target bot device (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Supports &#x60;Idempotency-Key&#x60; for safe retries. - Enforced by Casbin (&#x60;x-authz: {obj: channel, act: write}&#x60;). - Addressing another tenant&#39;s channel returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [channelId] - Channel ULID.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Channel] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Channel>> updateChannel({ 
    required String channelId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/channels/{channelId}'.replaceAll('{' r'channelId' '}', Uri.encodeComponent(channelId.toString()),);
    final _options = Options(
      method: r'PATCH',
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

    Channel? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Channel, Channel>(rawData, 'Channel', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Channel>(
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
