//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/balance.dart';
import 'package:hugo_api/src/model/billing_budget_response.dart';
import 'package:hugo_api/src/model/billing_webhook_result.dart';
import 'package:hugo_api/src/model/checkout_request.dart';
import 'package:hugo_api/src/model/checkout_session.dart';
import 'package:hugo_api/src/model/list_invoices200_response.dart';
import 'package:hugo_api/src/model/list_price_list200_response.dart';
import 'package:hugo_api/src/model/list_usage200_response.dart';
import 'package:hugo_api/src/model/per_user_budget_response.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/put_billing_budget_request.dart';
import 'package:hugo_api/src/model/put_per_user_budget_request.dart';
import 'package:hugo_api/src/model/usage_budget.dart';
import 'package:hugo_api/src/model/usage_export.dart';
import 'package:hugo_api/src/model/usage_summary.dart';

class BillingApi {

  final Dio _dio;

  const BillingApi(this._dio);

  /// Create checkout
  /// Creates a prepaid HUGO Cloud credit top-up checkout session via &#x60;ports.Billing&#x60;. Supports idempotent replay via &#x60;Idempotency-Key&#x60;.
  ///
  /// Parameters:
  /// * [checkoutRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [CheckoutSession] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<CheckoutSession>> createCheckout({ 
    required CheckoutRequest checkoutRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/checkout';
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
      _bodyData = jsonEncode(checkoutRequest);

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

    CheckoutSession? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<CheckoutSession, CheckoutSession>(rawData, 'CheckoutSession', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<CheckoutSession>(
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

  /// Export usage ledger (CSV or JSON)
  /// Exports tenant-scoped usage ledger rows as CSV (&#x60;format&#x3D;csv&#x60;, default) or structured JSON (&#x60;format&#x3D;json&#x60;) with full CR-012 billing columns.
  ///
  /// Parameters:
  /// * [format] - Export format (`csv` or `json`, defaults to `csv`).
  /// * [cursor] 
  /// * [limit] 
  /// * [hostedBy] 
  /// * [billingMode] 
  /// * [kind] 
  /// * [callKind] 
  /// * [provider] 
  /// * [model] 
  /// * [sku] 
  /// * [botId] 
  /// * [runId] 
  /// * [rootRunId] 
  /// * [from] 
  /// * [to] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [String] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<String>> exportUsage({ 
    String? format,
    String? cursor,
    int? limit = 50,
    String? hostedBy,
    String? billingMode,
    String? kind,
    String? callKind,
    String? provider,
    String? model,
    String? sku,
    String? botId,
    String? runId,
    String? rootRunId,
    DateTime? from,
    DateTime? to,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/usage/export';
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
      if (format != null) r'format': format,
      if (cursor != null) r'cursor': cursor,
      if (limit != null) r'limit': limit,
      if (hostedBy != null) r'hosted_by': hostedBy,
      if (billingMode != null) r'billing_mode': billingMode,
      if (kind != null) r'kind': kind,
      if (callKind != null) r'call_kind': callKind,
      if (provider != null) r'provider': provider,
      if (model != null) r'model': model,
      if (sku != null) r'sku': sku,
      if (botId != null) r'bot_id': botId,
      if (runId != null) r'run_id': runId,
      if (rootRunId != null) r'root_run_id': rootRunId,
      if (from != null) r'from': from,
      if (to != null) r'to': to,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    String? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<String, String>(rawData, 'String', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<String>(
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

  /// Get balance
  /// Returns the authenticated tenant&#39;s prepaid HUGO Cloud credit balance, reserved holds, spendable credit, and current-month HUGO Cloud spend against the active account-default budget.
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Balance] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Balance>> getBalance({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/balance';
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

    Balance? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Balance, Balance>(rawData, 'Balance', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Balance>(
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

  /// Get monthly HUGO Cloud spend budget
  /// Returns the tenant&#39;s monthly HUGO Cloud spend budget (account default and optional per-bot overrides) alongside current calendar-month &#x60;hugo_cloud&#x60; spend. BYOK and local usage are excluded from budget limits.
  ///
  /// Parameters:
  /// * [botId] - Optional bot ULID to inspect a per-bot override budget.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BillingBudgetResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BillingBudgetResponse>> getBillingBudget({ 
    String? botId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/budget';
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
      if (botId != null) r'bot_id': botId,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    BillingBudgetResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BillingBudgetResponse, BillingBudgetResponse>(rawData, 'BillingBudgetResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BillingBudgetResponse>(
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

  /// Get organization per-user budget and member spend status
  /// Returns the organization&#39;s global per-user monthly budget configuration (soft alert email threshold and hard stop threshold in cents) alongside every org member&#39;s current billing period HUGO Cloud spend and budget enforcement status (&#x60;ok&#x60;, &#x60;soft_alert_sent&#x60;, &#x60;hard_stopped&#x60;) (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: billing, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PerUserBudgetResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PerUserBudgetResponse>> getPerUserBudget({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/per-user-budget';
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

    PerUserBudgetResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PerUserBudgetResponse, PerUserBudgetResponse>(rawData, 'PerUserBudgetResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PerUserBudgetResponse>(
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

  /// Grouped usage and cost summary
  /// Aggregates tenant usage and cost by model, SKU, call kind, usage kind, provider, hosted_by/billing_mode, bot, run, or UTC day, keeping HUGO Cloud billed charges strictly separated from BYOK estimated reference costs and local telemetry.
  ///
  /// Parameters:
  /// * [groupBy] - Aggregation dimension (defaults to `hosted_by`).
  /// * [hostedBy] 
  /// * [billingMode] 
  /// * [kind] 
  /// * [callKind] 
  /// * [provider] 
  /// * [model] 
  /// * [sku] 
  /// * [botId] 
  /// * [runId] 
  /// * [rootRunId] 
  /// * [from] 
  /// * [to] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UsageSummary] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UsageSummary>> getUsageSummary({ 
    String? groupBy,
    String? hostedBy,
    String? billingMode,
    String? kind,
    String? callKind,
    String? provider,
    String? model,
    String? sku,
    String? botId,
    String? runId,
    String? rootRunId,
    DateTime? from,
    DateTime? to,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/usage/summary';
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
      if (groupBy != null) r'group_by': groupBy,
      if (hostedBy != null) r'hosted_by': hostedBy,
      if (billingMode != null) r'billing_mode': billingMode,
      if (kind != null) r'kind': kind,
      if (callKind != null) r'call_kind': callKind,
      if (provider != null) r'provider': provider,
      if (model != null) r'model': model,
      if (sku != null) r'sku': sku,
      if (botId != null) r'bot_id': botId,
      if (runId != null) r'run_id': runId,
      if (rootRunId != null) r'root_run_id': rootRunId,
      if (from != null) r'from': from,
      if (to != null) r'to': to,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    UsageSummary? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UsageSummary, UsageSummary>(rawData, 'UsageSummary', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UsageSummary>(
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

  /// List invoices
  /// Lists tenant-scoped invoices ordered newest first with keyset cursor pagination.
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
  /// Returns a [Future] containing a [Response] with a [ListInvoices200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListInvoices200Response>> listInvoices({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/invoices';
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

    ListInvoices200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListInvoices200Response, ListInvoices200Response>(rawData, 'ListInvoices200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListInvoices200Response>(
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

  /// List effective HUGO Cloud rate card
  /// Lists effective HUGO Cloud price-list SKU entries covering LLM, router, embedding, multimodal, compute, browser, routine, storage, and MCP metering.
  ///
  /// Parameters:
  /// * [skuKind] - Filter by SKU kind (`llm`, `router`, `embedding`, `multimodal`, `computer`, `browser`, `routine`, `storage`, `mcp`).
  /// * [provider] - Filter by normalized upstream provider slug.
  /// * [includeDisabled] - Include disabled SKUs when set to `true`.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListPriceList200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListPriceList200Response>> listPriceList({ 
    String? skuKind,
    String? provider,
    bool? includeDisabled,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/price-list';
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
      if (skuKind != null) r'sku_kind': skuKind,
      if (provider != null) r'provider': provider,
      if (includeDisabled != null) r'include_disabled': includeDisabled,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListPriceList200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListPriceList200Response, ListPriceList200Response>(rawData, 'ListPriceList200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListPriceList200Response>(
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

  /// List usage
  /// Lists tenant-scoped usage ledger entries with full CR-012 token breakdown, provider/markup/billed cost separation, and HUGO Cloud vs BYOK/local attribution filters.
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [hostedBy] - Filter by execution/billing source (`hugo_cloud`, `byok`, `local`, or `platform_included`).
  /// * [billingMode] - Canonical alias for `hosted_by` (`hugo_cloud`, `byok`, `local`, `platform_included`; also accepts `platform_managed` and `tenant_byok`).
  /// * [kind] - Filter by usage kind (`llm`, `router`, `embedding`, `multimodal`, `computer`, `browser`, `routine`, `storage`, `mcp`).
  /// * [callKind] - Filter by call kind (`turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, `subagent`, `resource`).
  /// * [provider] - Filter by normalized upstream provider slug (e.g. `openai`, `anthropic`, `hugo_cloud`).
  /// * [model] - Filter by model identifier.
  /// * [sku] - Filter by canonical SKU identifier.
  /// * [botId] - Filter by bot ULID.
  /// * [runId] - Filter by run ULID.
  /// * [rootRunId] - Filter by root run ULID across subagent trees.
  /// * [from] - Inclusive RFC3339 lower bound on `created_at`.
  /// * [to] - Exclusive RFC3339 upper bound on `created_at`.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListUsage200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListUsage200Response>> listUsage({ 
    String? cursor,
    int? limit = 50,
    String? hostedBy,
    String? billingMode,
    String? kind,
    String? callKind,
    String? provider,
    String? model,
    String? sku,
    String? botId,
    String? runId,
    String? rootRunId,
    DateTime? from,
    DateTime? to,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/usage';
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
      if (hostedBy != null) r'hosted_by': hostedBy,
      if (billingMode != null) r'billing_mode': billingMode,
      if (kind != null) r'kind': kind,
      if (callKind != null) r'call_kind': callKind,
      if (provider != null) r'provider': provider,
      if (model != null) r'model': model,
      if (sku != null) r'sku': sku,
      if (botId != null) r'bot_id': botId,
      if (runId != null) r'run_id': runId,
      if (rootRunId != null) r'root_run_id': rootRunId,
      if (from != null) r'from': from,
      if (to != null) r'to': to,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListUsage200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListUsage200Response, ListUsage200Response>(rawData, 'ListUsage200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListUsage200Response>(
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

  /// Create or update monthly HUGO Cloud spend budget
  /// Creates or atomically updates an account-default or per-bot monthly HUGO Cloud spend budget with optimistic concurrency (&#x60;base_version&#x60;).
  ///
  /// Parameters:
  /// * [putBillingBudgetRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UsageBudget] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UsageBudget>> putBillingBudget({ 
    required PutBillingBudgetRequest putBillingBudgetRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/budget';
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
      _bodyData = jsonEncode(putBillingBudgetRequest);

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

    UsageBudget? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UsageBudget, UsageBudget>(rawData, 'UsageBudget', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UsageBudget>(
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

  /// Update organization per-user soft and hard monthly budget
  /// Creates or updates the organization&#39;s global per-user monthly budget configuration (&#x60;enabled&#x60;, &#x60;soft_budget_cents&#x60;, &#x60;hard_budget_cents&#x60;) with optimistic concurrency (&#x60;base_version&#x60;). Crossing &#x60;soft_budget_cents&#x60; dispatches a once-per-period alert email to the member; crossing &#x60;hard_budget_cents&#x60; blocks further metered HUGO Cloud usage for that member until the next billing period or cap increase (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: billing, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [putPerUserBudgetRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PerUserBudgetResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PerUserBudgetResponse>> putPerUserBudget({ 
    required PutPerUserBudgetRequest putPerUserBudgetRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/per-user-budget';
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
      _bodyData = jsonEncode(putPerUserBudgetRequest);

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

    PerUserBudgetResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PerUserBudgetResponse, PerUserBudgetResponse>(rawData, 'PerUserBudgetResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PerUserBudgetResponse>(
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

  /// Receive billing webhook
  /// Receives a signed billing provider webhook (&#x60;X-Hugo-Signature&#x60; or &#x60;Stripe-Signature&#x60;), verifies the HMAC signature against the configured secret, and atomically deduplicates credit top-ups and paid invoice rows by webhook event ID.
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
  /// Returns a [Future] containing a [Response] with a [BillingWebhookResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BillingWebhookResult>> receiveBillingWebhook({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/billing/webhook';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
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

    BillingWebhookResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BillingWebhookResult, BillingWebhookResult>(rawData, 'BillingWebhookResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BillingWebhookResult>(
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
