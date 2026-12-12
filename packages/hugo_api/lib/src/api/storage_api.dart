//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/clear_local_cache_request.dart';
import 'package:hugo_api/src/model/clear_local_cache_result.dart';
import 'package:hugo_api/src/model/pin_storage_object_request.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/put_storage_policy_request.dart';
import 'package:hugo_api/src/model/storage_category.dart';
import 'package:hugo_api/src/model/storage_object.dart';
import 'package:hugo_api/src/model/storage_object_list.dart';
import 'package:hugo_api/src/model/storage_policy.dart';
import 'package:hugo_api/src/model/storage_summary.dart';
import 'package:hugo_api/src/model/storage_tier.dart';

class StorageApi {

  final Dio _dio;

  const StorageApi(this._dio);

  /// Clear local cache
  /// Evicts unpinned, &#x60;cloud_synced&#x3D;true&#x60; &#x60;local_cache&#x60; objects for the requested categories (or all six managed cache categories when &#x60;categories&#x60; is omitted).  Pinned items, unsynced local items, and the protected &#x60;browser_auth_profiles&#x60; store are never deleted. Explicitly passing &#x60;browser_auth_profiles&#x60; in &#x60;categories&#x60; is rejected with &#x60;422 validation_failed&#x60;. Enforced by Casbin (&#x60;x-authz: {obj: storage, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [idempotencyKey] 
  /// * [clearLocalCacheRequest] - Optional device ID and subset of managed cache categories to clear.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ClearLocalCacheResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ClearLocalCacheResult>> clearLocalCache({ 
    String? idempotencyKey,
    ClearLocalCacheRequest? clearLocalCacheRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/storage/cache/clear';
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
      _bodyData = jsonEncode(clearLocalCacheRequest);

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

    ClearLocalCacheResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ClearLocalCacheResult, ClearLocalCacheResult>(rawData, 'ClearLocalCacheResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ClearLocalCacheResult>(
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

  /// Get storage summary
  /// Returns the tenant-scoped storage tier summary and local cache quota accounting across all six managed cache categories (&#x60;artifacts&#x60;, &#x60;recordings&#x60;, &#x60;browser_cache&#x60;, &#x60;skill_venvs&#x60;, &#x60;offline_db&#x60;, &#x60;logs_temp&#x60;).  &#x60;browser_auth_profiles&#x60; is strictly isolated from local cache eviction and &#x60;Clear Cache&#x60;; &#x60;protect_auth_profiles&#x60; is always reported as &#x60;true&#x60;. Enforced by Casbin (&#x60;x-authz: {obj: storage, act: read}&#x60;). Requesting a &#x60;device_id&#x60; belonging to another tenant always returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [deviceId] - Optional ULID of a tenant-owned device to inspect. Omit to summarize the tenant's primary storage device.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [StorageSummary] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<StorageSummary>> getStorageSummary({ 
    String? deviceId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/storage/summary';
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
      if (deviceId != null) r'device_id': deviceId,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    StorageSummary? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<StorageSummary, StorageSummary>(rawData, 'StorageSummary', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<StorageSummary>(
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

  /// List storage objects
  /// Lists tenant-scoped tiered storage objects tracked in &#x60;storage_object_tiers&#x60;, optionally filtered by &#x60;device_id&#x60;, &#x60;category&#x60;, &#x60;tier&#x60;, and &#x60;pinned&#x60; status.  Enforced by Casbin (&#x60;x-authz: {obj: storage, act: read}&#x60;). Requesting a &#x60;device_id&#x60; belonging to another tenant returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [deviceId] - Optional ULID of a tenant-owned device to filter objects by.
  /// * [category] - Optional storage category filter.
  /// * [tier] - Optional storage tier filter (`cloud`, `host`, or `local_cache`).
  /// * [pinned] - Optional boolean filter for pinned (`true`) or unpinned (`false`) objects.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [StorageObjectList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<StorageObjectList>> listStorageObjects({ 
    String? deviceId,
    StorageCategory? category,
    StorageTier? tier,
    bool? pinned,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/storage/objects';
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
      if (deviceId != null) r'device_id': deviceId,
      if (category != null) r'category': category,
      if (tier != null) r'tier': tier,
      if (pinned != null) r'pinned': pinned,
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

    StorageObjectList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<StorageObjectList, StorageObjectList>(rawData, 'StorageObjectList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<StorageObjectList>(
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

  /// Pin storage object
  /// Pins a tenant-scoped storage object by SHA-256 digest so automatic LRU eviction and &#x60;Clear Cache&#x60; skip it.  Enforced by Casbin (&#x60;x-authz: {obj: storage, act: write}&#x60;). Missing or cross-tenant objects always return &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [sha] - Lowercase 64-character hex SHA-256 digest of the blob to pin.
  /// * [idempotencyKey] 
  /// * [pinStorageObjectRequest] - Optional device scope for pinning the object.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [StorageObject] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<StorageObject>> pinStorageObject({ 
    required String sha,
    String? idempotencyKey,
    PinStorageObjectRequest? pinStorageObjectRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/storage/objects/{sha}/pin'.replaceAll('{' r'sha' '}', Uri.encodeComponent(sha.toString()),);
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
      _bodyData = jsonEncode(pinStorageObjectRequest);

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

    StorageObject? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<StorageObject, StorageObject>(rawData, 'StorageObject', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<StorageObject>(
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

  /// Update storage policy
  /// Creates or updates the per-device storage tiering policy and local cache quota cap (&#x60;cache_cap_bytes&#x60;, &#x60;default_tier&#x60;, &#x60;eviction_policy&#x60;, &#x60;protect_auth_profiles&#x60;).  Enforced by Casbin (&#x60;x-authz: {obj: storage, act: admin}&#x60;). Only &#x60;owner&#x60; and &#x60;admin&#x60; roles may modify storage policies; &#x60;member&#x60;, &#x60;approver&#x60;, and &#x60;viewer&#x60; roles receive &#x60;403 forbidden&#x60;. Targeting another tenant&#39;s device returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [putStoragePolicyRequest] - Device storage policy and local cache cap update.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [StoragePolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<StoragePolicy>> putStoragePolicy({ 
    required PutStoragePolicyRequest putStoragePolicyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/storage/policy';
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
      _bodyData = jsonEncode(putStoragePolicyRequest);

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

    StoragePolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<StoragePolicy, StoragePolicy>(rawData, 'StoragePolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<StoragePolicy>(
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

  /// Unpin storage object
  /// Unpins a tenant-scoped storage object by SHA-256 digest so it becomes eligible for automatic LRU eviction and &#x60;Clear Cache&#x60; once synced to cloud.  Enforced by Casbin (&#x60;x-authz: {obj: storage, act: write}&#x60;). Missing or cross-tenant objects always return &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [sha] - Lowercase 64-character hex SHA-256 digest of the blob to unpin.
  /// * [idempotencyKey] 
  /// * [pinStorageObjectRequest] - Optional device scope for unpinning the object.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [StorageObject] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<StorageObject>> unpinStorageObject({ 
    required String sha,
    String? idempotencyKey,
    PinStorageObjectRequest? pinStorageObjectRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/storage/objects/{sha}/unpin'.replaceAll('{' r'sha' '}', Uri.encodeComponent(sha.toString()),);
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
      _bodyData = jsonEncode(pinStorageObjectRequest);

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

    StorageObject? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<StorageObject, StorageObject>(rawData, 'StorageObject', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<StorageObject>(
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
