//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/kv_bot_namespace.dart';
import 'package:hugo_api/src/model/kv_entry.dart';
import 'package:hugo_api/src/model/kv_entry_list.dart';
import 'package:hugo_api/src/model/kv_put_request.dart';
import 'package:hugo_api/src/model/problem.dart';

class KvApi {

  final Dio _dio;

  const KvApi(this._dio);

  /// Delete a account-scoped KV entry
  /// Deletes one entry from the account-wide shared namespace every bot in the account can read. 
  ///
  /// Parameters:
  /// * [key] - KV key (no `/`; use `.` or `:` for hierarchy).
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
  Future<Response<void>> deleteAccountKV({ 
    required String key,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/kv/{key}'.replaceAll('{' r'key' '}', Uri.encodeComponent(key.toString()),);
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

  /// Delete a bot-scoped KV entry
  /// Deletes one entry from the bot&#39;s &#x60;bot&#x60; namespace or, with &#x60;namespace&#x3D;task&amp;task_slug&#x3D;&#x60;, one named task&#39;s namespace. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [key] - KV key (no `/`; use `.` or `:` for hierarchy).
  /// * [namespace] - Bot-scoped KV namespace (`bot` or `task`).
  /// * [taskSlug] - Named task slug.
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
  Future<Response<void>> deleteBotKV({ 
    required String botId,
    required String key,
    KVBotNamespace? namespace,
    String? taskSlug,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/kv/{key}'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),).replaceAll('{' r'key' '}', Uri.encodeComponent(key.toString()),);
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

    final _queryParameters = <String, dynamic>{
      if (namespace != null) r'namespace': namespace,
      if (taskSlug != null) r'task_slug': taskSlug,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    return _response;
  }

  /// Get a account-scoped KV entry
  /// Reads one entry from the account-wide shared namespace every bot in the account can read. Expired entries answer &#x60;404&#x60;. 
  ///
  /// Parameters:
  /// * [key] - KV key (no `/`; use `.` or `:` for hierarchy).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KVEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KVEntry>> getAccountKV({ 
    required String key,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/kv/{key}'.replaceAll('{' r'key' '}', Uri.encodeComponent(key.toString()),);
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

    KVEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KVEntry, KVEntry>(rawData, 'KVEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KVEntry>(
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

  /// Get a bot-scoped KV entry
  /// Reads one entry from the bot&#39;s &#x60;bot&#x60; namespace or, with &#x60;namespace&#x3D;task&amp;task_slug&#x3D;&#x60;, one named task&#39;s namespace. Expired entries answer &#x60;404&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [key] - KV key (no `/`; use `.` or `:` for hierarchy).
  /// * [namespace] - Bot-scoped KV namespace (`bot` or `task`).
  /// * [taskSlug] - Named task slug.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KVEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KVEntry>> getBotKV({ 
    required String botId,
    required String key,
    KVBotNamespace? namespace,
    String? taskSlug,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/kv/{key}'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),).replaceAll('{' r'key' '}', Uri.encodeComponent(key.toString()),);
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
      if (namespace != null) r'namespace': namespace,
      if (taskSlug != null) r'task_slug': taskSlug,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    KVEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KVEntry, KVEntry>(rawData, 'KVEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KVEntry>(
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

  /// List account-scoped KV entries
  /// Lists key-value entries in the account-wide shared namespace every bot in the account can read (&#x60;D-082&#x60;). Expired TTL entries are hidden unless &#x60;include_expired&#x60;. 
  ///
  /// Parameters:
  /// * [prefix] - Key prefix filter.
  /// * [pinned] - Only entries rendered into the `ctx.kv.pinned` prompt slot.
  /// * [includeExpired] - Include expired (TTL) entries not yet swept.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KVEntryList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KVEntryList>> listAccountKV({ 
    String? prefix,
    bool? pinned,
    bool? includeExpired,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/kv';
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
      if (prefix != null) r'prefix': prefix,
      if (pinned != null) r'pinned': pinned,
      if (includeExpired != null) r'include_expired': includeExpired,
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

    KVEntryList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KVEntryList, KVEntryList>(rawData, 'KVEntryList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KVEntryList>(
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

  /// List bot-scoped KV entries
  /// Lists key-value entries in the bot&#39;s &#x60;bot&#x60; namespace or, with &#x60;namespace&#x3D;task&amp;task_slug&#x3D;&#x60;, one named task&#39;s namespace (&#x60;D-082&#x60;). Expired TTL entries are hidden unless &#x60;include_expired&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [namespace] - Bot-scoped KV namespace (`bot` or `task`).
  /// * [taskSlug] - Named task slug.
  /// * [prefix] - Key prefix filter.
  /// * [pinned] - Only entries rendered into the `ctx.kv.pinned` prompt slot.
  /// * [includeExpired] - Include expired (TTL) entries not yet swept.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KVEntryList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KVEntryList>> listBotKV({ 
    required String botId,
    KVBotNamespace? namespace,
    String? taskSlug,
    String? prefix,
    bool? pinned,
    bool? includeExpired,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/kv'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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
      if (namespace != null) r'namespace': namespace,
      if (taskSlug != null) r'task_slug': taskSlug,
      if (prefix != null) r'prefix': prefix,
      if (pinned != null) r'pinned': pinned,
      if (includeExpired != null) r'include_expired': includeExpired,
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

    KVEntryList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KVEntryList, KVEntryList>(rawData, 'KVEntryList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KVEntryList>(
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

  /// Set a account-scoped KV entry
  /// Creates or replaces one entry in the account-wide shared namespace every bot in the account can read. &#x60;expected_version: 0&#x60; &#x3D; create-only; a stale version answers &#x60;409 conflict&#x60; with the current version. Values are typed JSON up to 64 KiB; keys up to 128 characters; at most 1000 keys per bot; secrets are rejected with &#x60;422 secret_value_rejected&#x60;. A person write clears &#x60;tainted&#x60;. 
  ///
  /// Parameters:
  /// * [key] - KV key (no `/`; use `.` or `:` for hierarchy).
  /// * [kVPutRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KVEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KVEntry>> putAccountKV({ 
    required String key,
    required KVPutRequest kVPutRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/kv/{key}'.replaceAll('{' r'key' '}', Uri.encodeComponent(key.toString()),);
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
      _bodyData = jsonEncode(kVPutRequest);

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

    KVEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KVEntry, KVEntry>(rawData, 'KVEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KVEntry>(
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

  /// Set a bot-scoped KV entry
  /// Creates or replaces one entry in the bot&#39;s &#x60;bot&#x60; namespace or, with &#x60;namespace&#x3D;task&amp;task_slug&#x3D;&#x60;, one named task&#39;s namespace. &#x60;expected_version: 0&#x60; &#x3D; create-only; a stale version answers &#x60;409 conflict&#x60; with the current version. Values are typed JSON up to 64 KiB; keys up to 128 characters; at most 1000 keys per bot; secrets are rejected with &#x60;422 secret_value_rejected&#x60;. A person write clears &#x60;tainted&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [key] - KV key (no `/`; use `.` or `:` for hierarchy).
  /// * [kVPutRequest] 
  /// * [namespace] - Bot-scoped KV namespace (`bot` or `task`).
  /// * [taskSlug] - Named task slug.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [KVEntry] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<KVEntry>> putBotKV({ 
    required String botId,
    required String key,
    required KVPutRequest kVPutRequest,
    KVBotNamespace? namespace,
    String? taskSlug,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/kv/{key}'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),).replaceAll('{' r'key' '}', Uri.encodeComponent(key.toString()),);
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

    final _queryParameters = <String, dynamic>{
      if (namespace != null) r'namespace': namespace,
      if (taskSlug != null) r'task_slug': taskSlug,
    };

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(kVPutRequest);

    } catch(error, stackTrace) {
      throw DioException(
         requestOptions: _options.compose(
          _dio.options,
          _path,
          queryParameters: _queryParameters,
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
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    KVEntry? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<KVEntry, KVEntry>(rawData, 'KVEntry', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<KVEntry>(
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
