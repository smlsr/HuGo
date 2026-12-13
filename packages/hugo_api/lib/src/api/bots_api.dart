//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/bot.dart';
import 'package:hugo_api/src/model/list_bots200_response.dart';
import 'package:hugo_api/src/model/problem.dart';

class BotsApi {

  final Dio _dio;

  const BotsApi(this._dio);

  /// Create bot
  /// Creates a new bot in the caller&#39;s tenant account, validates optional &#x60;default_selection&#x60; (&#x60;cloud | profile | manual&#x60;) against &#x60;account_model_policies&#x60; (&#x60;403 model_policy_violation&#x60; on policy denial; &#x60;404&#x60; for cross-tenant or missing &#x60;profile_id&#x60;), persists the cloud copy, and enqueues an ordered &#x60;bot.create&#x60; command for the target device so writes succeed even when the bot is offline (&#x60;DOMAIN-FLOWS.md&#x60; F4).  Accepted JSON fields: - &#x60;name&#x60; (string, required, 1..128 chars) - &#x60;id&#x60; (optional 26-char Crockford ULID) - &#x60;avatar&#x60; (optional string) - &#x60;instructions&#x60; (optional string, standing SOUL.md instructions) - &#x60;models&#x60; (optional JSON object mapping roles to engine/model specs) - &#x60;default_selection&#x60; (optional &#x60;ModelSelection&#x60;: &#x60;cloud | profile | manual&#x60;) - &#x60;computer_id&#x60; (optional 26-char ULID) - &#x60;placement&#x60; (optional: &#x60;host&#x60;, &#x60;companion&#x60;, &#x60;host_with_failover&#x60;, &#x60;local&#x60;, &#x60;cloud&#x60;, &#x60;hybrid&#x60;; default &#x60;host&#x60;) - &#x60;approval_mode&#x60; (optional: &#x60;ask&#x60;, &#x60;auto&#x60;, &#x60;full&#x60;, &#x60;safe&#x60;, &#x60;normal&#x60;, &#x60;ask_all&#x60;, &#x60;full_auto&#x60;; default &#x60;ask&#x60;) - &#x60;memory_on&#x60; (optional boolean; default &#x60;true&#x60;) - &#x60;device_id&#x60; (optional target device ULID for initial command routing)  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: write}&#x60;). - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [requestBody] - Bot configuration fields; see operation description for validation rules.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> createBot({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots';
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// Delete bot
  /// Soft-deletes a bot in the caller&#39;s tenant account and enqueues an ordered &#x60;bot.delete&#x60; command for device sync (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: admin}&#x60; — &#x60;owner&#x60; and   &#x60;admin&#x60; allowed; &#x60;member&#x60;, &#x60;viewer&#x60;, &#x60;approver&#x60; receive &#x60;403 forbidden&#x60;). - Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60; with no existence leak. - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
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
  Future<Response<void>> deleteBot({ 
    required String botId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

  /// Export bot
  /// Exports a portable, secret-free bot definition (including standing instructions, model role mappings, &#x60;default_selection&#x60;, non-secret capability grants, and &#x60;exported_at&#x60; timestamp; credentials, API keys, connections, and tenant IDs are strictly excluded) from the cloud copy.  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: read}&#x60;). - Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
  /// * [requestBody] - Optional export options (`include_grants` boolean, default `true`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> exportBot({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/export'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// Get bot
  /// Fetches one active bot by ULID (or unique tenant-scoped name) from the cloud store copy. Cross-tenant bot identifiers return &#x60;404 not_found&#x60; with no existence leak.  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> getBot({ 
    required String botId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// Get bot grants
  /// Returns the bot projection with its current non-secret &#x60;grants&#x60; array from &#x60;bot_grants&#x60;, served from the cloud copy (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: read}&#x60;). - Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> getBotGrants({ 
    required String botId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/grants'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// Import bot
  /// Imports a bot definition (flat template or &#x60;{bot, grants}&#x60; envelope) into the caller&#39;s tenant account, excluding any credentials or cross-tenant identifiers, validates optional &#x60;default_selection&#x60; against org policy, atomically persists the bot and its non-secret &#x60;bot_grants&#x60;, and enqueues an ordered &#x60;bot.import&#x60; command for device sync (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: write}&#x60;). - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [requestBody] - Flat bot export template or `{bot, grants}` bundle (secrets excluded).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> importBot({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/import';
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// List bots
  /// Returns a deterministically ordered, cursor-paginated page of active (non-deleted) bots owned by the caller&#39;s active tenant account, served from the cloud store copy (available when paired devices are offline per &#x60;DOMAIN-FLOWS.md&#x60; F4). Emits an RFC 8288 &#x60;Link: &lt;...&gt;; rel&#x3D;\&quot;next\&quot;&#x60; header when additional pages exist.  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: read}&#x60;). - Supports optional exact-match filters via query parameters (&#x60;placement&#x60;,   &#x60;approval_mode&#x60;, &#x60;name&#x60;, &#x60;computer_id&#x60;, &#x60;memory_on&#x60;). 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [placement] - Optional exact-match filter on bot placement.
  /// * [approvalMode] - Optional exact-match filter on bot approval mode.
  /// * [name] - Optional exact-match filter on bot name.
  /// * [computerId] - Optional exact-match filter on target computer ULID.
  /// * [memoryOn] - Optional exact-match filter on whether bot memory is enabled.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListBots200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListBots200Response>> listBots({ 
    String? cursor,
    int? limit = 50,
    String? placement,
    String? approvalMode,
    String? name,
    String? computerId,
    bool? memoryOn,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots';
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
      if (placement != null) r'placement': placement,
      if (approvalMode != null) r'approval_mode': approvalMode,
      if (name != null) r'name': name,
      if (computerId != null) r'computer_id': computerId,
      if (memoryOn != null) r'memory_on': memoryOn,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListBots200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListBots200Response, ListBots200Response>(rawData, 'ListBots200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListBots200Response>(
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

  /// Put bot grants
  /// Atomically replaces the bot&#39;s non-secret &#x60;bot_grants&#x60; set, bumps the bot&#39;s &#x60;version&#x60;, and enqueues an ordered &#x60;bot.grants.put&#x60; command for device sync (&#x60;DOMAIN-FLOWS.md&#x60; F4). Accepts &#x60;grants&#x60; (or &#x60;items&#x60;) as an array of &#x60;{kind, ref}&#x60; entries or a category map (&#x60;{mcp: [...], skills: [...]}&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: write}&#x60;). - Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
  /// * [requestBody] - Full replacement grant set (`grants` array of `{kind, ref}` or category map; optional `base_version`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> putBotGrants({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/grants'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// Put bot instructions
  /// Replaces a bot&#39;s standing &#x60;SOUL.md&#x60; instructions (&#x60;instructions&#x60;, &#x60;soul&#x60;, or &#x60;content&#x60;), optionally checks &#x60;version&#x60;/&#x60;base_version&#x60; for optimistic concurrency (&#x60;409 conflict&#x60;), bumps &#x60;version&#x60;, and enqueues an ordered &#x60;bot.instructions.put&#x60; command for device sync (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: write}&#x60;). - Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
  /// * [requestBody] - Standing instructions payload (`instructions` string; optional `base_version`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> putBotInstructions({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/instructions'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// Set bot placement
  /// Updates a bot&#39;s execution placement (&#x60;host&#x60;, &#x60;companion&#x60;, &#x60;host_with_failover&#x60;, or local aliases &#x60;local&#x60;, &#x60;cloud&#x60;, &#x60;hybrid&#x60;), optional &#x60;computer_id&#x60; and &#x60;device_id&#x60;, bumps &#x60;version&#x60;, and enqueues an ordered &#x60;bot.placement.set&#x60; command for device sync (&#x60;DOMAIN-FLOWS.md&#x60; F4, F5).  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: write}&#x60;). - Cross-tenant &#x60;botId&#x60; or &#x60;device_id&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
  /// * [requestBody] - Placement update (`placement` required; optional `computer_id`, `device_id`, `base_version`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> setBotPlacement({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/placement'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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

  /// Update bot
  /// Partially updates a bot in the caller&#39;s tenant account, enforcing optimistic concurrency when &#x60;version&#x60; / &#x60;base_version&#x60; is supplied (&#x60;409 conflict&#x60;), validating optional &#x60;default_selection&#x60; against &#x60;account_model_policies&#x60; (&#x60;403 model_policy_violation&#x60; on policy denial; &#x60;404&#x60; for cross-tenant or missing &#x60;profile_id&#x60;), bumping &#x60;version&#x60;, and enqueueing an ordered &#x60;bot.update&#x60; command for device sync (&#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by Casbin (&#x60;x-authz: {obj: bot, act: write}&#x60;). - Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;. - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID (or unique tenant-scoped bot name).
  /// * [requestBody] - Partial bot update payload (`name`, `avatar`, `instructions`, `models`, `default_selection`, `computer_id`, `placement`, `approval_mode`, `memory_on`, optional `version`/`base_version`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Bot] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Bot>> updateBot({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    Bot? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Bot, Bot>(rawData, 'Bot', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Bot>(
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
