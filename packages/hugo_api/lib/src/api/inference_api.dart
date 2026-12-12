//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/list_inference_models200_response.dart';
import 'package:hugo_api/src/model/problem.dart';

class InferenceApi {

  final Dio _dio;

  const InferenceApi(this._dio);

  /// Create chat completion
  /// OpenAI-compatible platform-managed chat completions proxy routed via Bifrost with the caller account&#39;s virtual key. Enforces Casbin (&#x60;inference:use&#x60;), per-account and per-key rate limits, monthly budget and prepaid credit reservation, unbuffered SSE streaming or JSON passthrough, and exact usage settlement even on client disconnect. Rejects tenant BYOK credential injection and &#x60;local:*&#x60; model references.
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [xHugoCallKind] - Optional usage attribution call kind (`turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, `subagent`).
  /// * [xHugoRun] - Optional run ULID for usage ledger attribution.
  /// * [xHugoRootRun] - Optional root run ULID for subagent attribution.
  /// * [xHugoBot] - Optional bot ULID for budget and usage attribution.
  /// * [xHugoConversation] - Optional conversation ULID for usage attribution and staged selection verification.
  /// * [xHugoSelection] - Optional F22 model selection ULID for usage attribution.
  /// * [xHugoSelectionId] - Optional F22 model selection ULID alias header.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Map<String, Object?>] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Map<String, Object?>>> createChatCompletion({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoCallKind,
    String? xHugoRun,
    String? xHugoRootRun,
    String? xHugoBot,
    String? xHugoConversation,
    String? xHugoSelection,
    String? xHugoSelectionId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/chat/completions';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoCallKind != null) r'X-Hugo-Call-Kind': xHugoCallKind,
        if (xHugoRun != null) r'X-Hugo-Run': xHugoRun,
        if (xHugoRootRun != null) r'X-Hugo-Root-Run': xHugoRootRun,
        if (xHugoBot != null) r'X-Hugo-Bot': xHugoBot,
        if (xHugoConversation != null) r'X-Hugo-Conversation': xHugoConversation,
        if (xHugoSelection != null) r'X-Hugo-Selection': xHugoSelection,
        if (xHugoSelectionId != null) r'X-Hugo-Selection-Id': xHugoSelectionId,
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

    Map<String, Object?>? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Map<String, Object?>, Object>(rawData, 'Map<String, Object?>', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Map<String, Object?>>(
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

  /// Create embedding
  /// OpenAI-compatible platform-managed embeddings proxy routed via Bifrost with prepaid credit reservation and exact usage settlement.
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [xHugoCallKind] - Optional usage attribution call kind.
  /// * [xHugoRun] - Optional run ULID for usage ledger attribution.
  /// * [xHugoRootRun] - Optional root run ULID for subagent attribution.
  /// * [xHugoBot] - Optional bot ULID for budget and usage attribution.
  /// * [xHugoConversation] - Optional conversation ULID for usage attribution.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Map<String, Object?>] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Map<String, Object?>>> createEmbedding({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoCallKind,
    String? xHugoRun,
    String? xHugoRootRun,
    String? xHugoBot,
    String? xHugoConversation,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/embeddings';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoCallKind != null) r'X-Hugo-Call-Kind': xHugoCallKind,
        if (xHugoRun != null) r'X-Hugo-Run': xHugoRun,
        if (xHugoRootRun != null) r'X-Hugo-Root-Run': xHugoRootRun,
        if (xHugoBot != null) r'X-Hugo-Bot': xHugoBot,
        if (xHugoConversation != null) r'X-Hugo-Conversation': xHugoConversation,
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

    Map<String, Object?>? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Map<String, Object?>, Object>(rawData, 'Map<String, Object?>', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Map<String, Object?>>(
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

  /// Create response
  /// OpenAI Responses API compatible platform-managed inference proxy routed via Bifrost with prepaid credit reservation, SSE or JSON passthrough, and exact usage settlement.
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [xHugoCallKind] - Optional usage attribution call kind.
  /// * [xHugoRun] - Optional run ULID for usage ledger attribution.
  /// * [xHugoRootRun] - Optional root run ULID for subagent attribution.
  /// * [xHugoBot] - Optional bot ULID for budget and usage attribution.
  /// * [xHugoConversation] - Optional conversation ULID for usage attribution and staged selection verification.
  /// * [xHugoSelection] - Optional F22 model selection ULID for usage attribution.
  /// * [xHugoSelectionId] - Optional F22 model selection ULID alias header.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Map<String, Object?>] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Map<String, Object?>>> createResponse({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoCallKind,
    String? xHugoRun,
    String? xHugoRootRun,
    String? xHugoBot,
    String? xHugoConversation,
    String? xHugoSelection,
    String? xHugoSelectionId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/responses';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoCallKind != null) r'X-Hugo-Call-Kind': xHugoCallKind,
        if (xHugoRun != null) r'X-Hugo-Run': xHugoRun,
        if (xHugoRootRun != null) r'X-Hugo-Root-Run': xHugoRootRun,
        if (xHugoBot != null) r'X-Hugo-Bot': xHugoBot,
        if (xHugoConversation != null) r'X-Hugo-Conversation': xHugoConversation,
        if (xHugoSelection != null) r'X-Hugo-Selection': xHugoSelection,
        if (xHugoSelectionId != null) r'X-Hugo-Selection-Id': xHugoSelectionId,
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

    Map<String, Object?>? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Map<String, Object?>, Object>(rawData, 'Map<String, Object?>', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Map<String, Object?>>(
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

  /// List inference models
  /// Returns enabled platform-managed HUGO Inference catalog entries from &#x60;price_list&#x60;, including logical aliases (&#x60;hugo/fast&#x60;, &#x60;hugo/smart&#x60;), pinned provider models (including &#x60;xai&#x60;), capabilities, and micro-dollar rates.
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
  /// Returns a [Future] containing a [Response] with a [ListInferenceModels200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListInferenceModels200Response>> listInferenceModels({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/models';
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

    ListInferenceModels200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListInferenceModels200Response, ListInferenceModels200Response>(rawData, 'ListInferenceModels200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListInferenceModels200Response>(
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
