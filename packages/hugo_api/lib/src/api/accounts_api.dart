//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/account.dart';
import 'package:hugo_api/src/model/account_summary.dart';
import 'package:hugo_api/src/model/create_team_mcp_server_request.dart';
import 'package:hugo_api/src/model/list_members200_response.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/put_team_permissions_request.dart';
import 'package:hugo_api/src/model/team_mcp_server.dart';
import 'package:hugo_api/src/model/team_mcp_server_list.dart';
import 'package:hugo_api/src/model/team_permission_delete_result.dart';
import 'package:hugo_api/src/model/team_permissions_config.dart';
import 'package:hugo_api/src/model/team_shared_integration.dart';
import 'package:hugo_api/src/model/team_shared_plugin.dart';
import 'package:hugo_api/src/model/team_shared_skill.dart';
import 'package:hugo_api/src/model/update_team_mcp_server_request.dart';
import 'package:hugo_api/src/model/upsert_team_shared_integration_request.dart';
import 'package:hugo_api/src/model/upsert_team_shared_plugin_request.dart';
import 'package:hugo_api/src/model/upsert_team_shared_skill_request.dart';

class AccountsApi {

  final Dio _dio;

  const AccountsApi(this._dio);

  /// Add a Team-Enabled MCP Server shared with all Org members (per-member auth enforced)
  /// Creates a Team-Enabled MCP Server shared with all members of an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;). &#x60;per_member_auth&#x60; is always forced to &#x60;true&#x60; — shared admin/org tokens are strictly disallowed; every member connects using their own per-user credentials.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). - Duplicate server &#x60;name&#x60; within the account returns &#x60;409&#x60;. 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [createTeamMcpServerRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamMcpServer] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamMcpServer>> createTeamMcpServer({ 
    required String accountId,
    required CreateTeamMcpServerRequest createTeamMcpServerRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/mcp-servers'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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
      _bodyData = jsonEncode(createTeamMcpServerRequest);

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

    TeamMcpServer? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamMcpServer, TeamMcpServer>(rawData, 'TeamMcpServer', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamMcpServer>(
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

  /// Remove a Team-Enabled MCP Server and cascade-revoke member auth rows
  /// Deletes a Team-Enabled MCP Server from the organization and scrubs all associated per-member encrypted credential rows.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). - Cross-tenant &#x60;accountId&#x60; or unknown &#x60;serverId&#x60; returns &#x60;404&#x60;. 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [serverId] - ULID of the Team-Enabled MCP Server.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamPermissionDeleteResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamPermissionDeleteResult>> deleteTeamMcpServer({ 
    required String accountId,
    required String serverId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),).replaceAll('{' r'serverId' '}', Uri.encodeComponent(serverId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    TeamPermissionDeleteResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamPermissionDeleteResult, TeamPermissionDeleteResult>(rawData, 'TeamPermissionDeleteResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamPermissionDeleteResult>(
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

  /// Remove a Team-Enabled Integration
  /// Deletes a Team-Enabled Integration entry from the organization.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [integrationId] - ULID of the Team-Enabled Integration.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamPermissionDeleteResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamPermissionDeleteResult>> deleteTeamSharedIntegration({ 
    required String accountId,
    required String integrationId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/integrations/{integrationId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),).replaceAll('{' r'integrationId' '}', Uri.encodeComponent(integrationId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    TeamPermissionDeleteResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamPermissionDeleteResult, TeamPermissionDeleteResult>(rawData, 'TeamPermissionDeleteResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamPermissionDeleteResult>(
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

  /// Remove a Team Plugin shared with Org members
  /// Deletes a Team Plugin entry from the organization&#39;s shared plugin catalog.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [pluginId] - ULID of the Team Plugin.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamPermissionDeleteResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamPermissionDeleteResult>> deleteTeamSharedPlugin({ 
    required String accountId,
    required String pluginId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/plugins/{pluginId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),).replaceAll('{' r'pluginId' '}', Uri.encodeComponent(pluginId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    TeamPermissionDeleteResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamPermissionDeleteResult, TeamPermissionDeleteResult>(rawData, 'TeamPermissionDeleteResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamPermissionDeleteResult>(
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

  /// Remove a Team Skill shared with Org members
  /// Removes a Team Skill entry from the organization&#39;s shared skill catalog.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [skillId] - ULID of the Team Skill.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamPermissionDeleteResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamPermissionDeleteResult>> deleteTeamSharedSkill({ 
    required String accountId,
    required String skillId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/skills/{skillId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),).replaceAll('{' r'skillId' '}', Uri.encodeComponent(skillId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    TeamPermissionDeleteResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamPermissionDeleteResult, TeamPermissionDeleteResult>(rawData, 'TeamPermissionDeleteResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamPermissionDeleteResult>(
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

  /// Get account
  /// Returns the caller&#39;s tenant account metadata from the cloud store (works while bot devices are offline).
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID (or slug resolved to the caller's account).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Account] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Account>> getAccount({ 
    required String accountId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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

    Account? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Account, Account>(rawData, 'Account', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Account>(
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

  /// Get Team/Org summary, shared resources, and active policy rules
  /// Returns the Team/Org or personal workspace metadata (&#x60;kind&#x60;, &#x60;membership_type&#x60;), counts (&#x60;member_count&#x60;, &#x60;bot_count&#x60;, &#x60;channel_count&#x60;, &#x60;connector_count&#x60;, &#x60;rule_count&#x60;), shared Org bots, and active Org policy/approval rules inherited by Org members (&#x60;CR-030&#x60;). Cross-tenant requests fail closed with &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID (or slug resolved to the caller's account).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [AccountSummary] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<AccountSummary>> getAccountSummary({ 
    required String accountId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/summary'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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

    AccountSummary? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<AccountSummary, AccountSummary>(rawData, 'AccountSummary', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<AccountSummary>(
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

  /// Get Team / Org Permissions governance configuration
  /// Returns the full Team / Org Permissions governance configuration for an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;): Personal MCP toggle and host-bound MCP Allow List, Team-Enabled MCP Servers (strictly &#x60;per_member_auth: true&#x60;), Team-Enabled Integrations + Personal Integrations toggle, Team Skills + Personal Skills toggle, Team Plugins + Personal Plugins toggle, Allowed Models + Personal Models &amp; BYOK + Cloud Inference toggles (synchronized with &#x60;team_inference_policies&#x60;), and policy summaries for Platform-layer Prompts and Team / Org Portal Storage.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: read}&#x60;). - Standalone &#x60;personal&#x60; accounts fail closed with &#x60;403 team_permissions_org_required&#x60;. - Cross-tenant &#x60;accountId&#x60; lookups return &#x60;404&#x60;. 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamPermissionsConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamPermissionsConfig>> getTeamPermissions({ 
    required String accountId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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

    TeamPermissionsConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamPermissionsConfig, TeamPermissionsConfig>(rawData, 'TeamPermissionsConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamPermissionsConfig>(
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

  /// Invite member
  /// Invites an existing or new user by email into the caller&#39;s tenant account with a canonical role (&#x60;owner&#x60;, &#x60;admin&#x60;, &#x60;member&#x60;, &#x60;viewer&#x60;, &#x60;approver&#x60;), creates the membership and grant, syncs Casbin &#x60;g&#x60; policy, and enqueues a &#x60;member.invited&#x60; command.
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID.
  /// * [requestBody] - Member invitation payload (`email` required, `role` required from `owner|admin|member|viewer|approver`, optional `display_name` and `auth_type`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Account] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Account>> inviteMember({ 
    required String accountId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/members'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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

    Account? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Account, Account>(rawData, 'Account', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Account>(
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

  /// List members
  /// Lists members of the caller&#39;s tenant account with opaque cursor pagination and RFC 8288 Link headers.
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID.
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListMembers200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListMembers200Response>> listMembers({ 
    required String accountId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/members'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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

    ListMembers200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListMembers200Response, ListMembers200Response>(rawData, 'ListMembers200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListMembers200Response>(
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

  /// List Team-Enabled MCP Servers shared with Org members
  /// Lists Team-Enabled MCP Server definitions configured for an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;). Every Team-Enabled MCP Server enforces &#x60;per_member_auth: true&#x60; so each member authenticates with their own credentials.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: read}&#x60;). - Never exposes individual member tokens or credentials. 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamMcpServerList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamMcpServerList>> listTeamMcpServers({ 
    required String accountId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/mcp-servers'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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

    TeamMcpServerList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamMcpServerList, TeamMcpServerList>(rawData, 'TeamMcpServerList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamMcpServerList>(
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

  /// Update Team / Org Permissions governance toggles, MCP Allow List, and Allowed Models
  /// Updates Team / Org Permissions policy settings for an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;): Personal MCP enablement, MCP Allow List, Personal Integrations/Skills/Plugins/BYOK enablement, Cloud Inference enablement, and Allowed Models (synchronized with &#x60;team_inference_policies&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). - Rejects malformed MCP allowlist entries with &#x60;422&#x60;. - Standalone &#x60;personal&#x60; accounts fail closed with &#x60;403 team_permissions_org_required&#x60;. 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [putTeamPermissionsRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamPermissionsConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamPermissionsConfig>> putTeamPermissions({ 
    required String accountId,
    required PutTeamPermissionsRequest putTeamPermissionsRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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
      _bodyData = jsonEncode(putTeamPermissionsRequest);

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

    TeamPermissionsConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamPermissionsConfig, TeamPermissionsConfig>(rawData, 'TeamPermissionsConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamPermissionsConfig>(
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

  /// Remove member
  /// Removes a member and their account-scoped grants from the caller&#39;s tenant account, removes Casbin &#x60;g&#x60; assignments, and enqueues a &#x60;member.removed&#x60; command. Refuses removing the last owner with 409 conflict.
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID.
  /// * [userId] - Target member user ULID.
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
  Future<Response<void>> removeMember({ 
    required String accountId,
    required String userId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/members/{userId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),).replaceAll('{' r'userId' '}', Uri.encodeComponent(userId.toString()),);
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

  /// Update account
  /// Updates mutable account metadata (&#x60;name&#x60;, &#x60;slug&#x60;) in the cloud store and enqueues &#x60;account.updated&#x60; commands to paired devices.
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID.
  /// * [requestBody] - Partial account update payload supporting `name` (1-128 chars) and `slug` (lowercase DNS slug, 2-64 chars).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Account] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Account>> updateAccount({ 
    required String accountId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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

    Account? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Account, Account>(rawData, 'Account', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Account>(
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

  /// Update member role
  /// Updates an existing tenant member&#39;s account-scoped role grant, atomically syncs Casbin &#x60;g&#x60; policy, and enqueues a &#x60;member.role_updated&#x60; command.
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID.
  /// * [userId] - Target member user ULID.
  /// * [requestBody] - Member role update payload (`role` required from `owner|admin|member|viewer|approver`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Account] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Account>> updateMemberRole({ 
    required String accountId,
    required String userId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/members/{userId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),).replaceAll('{' r'userId' '}', Uri.encodeComponent(userId.toString()),);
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

    Account? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Account, Account>(rawData, 'Account', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Account>(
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

  /// Update or enable/disable a Team-Enabled MCP Server
  /// Updates display metadata, URL, transport, auth type, scopes, or enabled flag of a Team-Enabled MCP Server. &#x60;per_member_auth&#x60; remains locked to &#x60;true&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). - Cross-tenant &#x60;accountId&#x60; or unknown &#x60;serverId&#x60; returns &#x60;404&#x60;. 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [serverId] - ULID of the Team-Enabled MCP Server.
  /// * [updateTeamMcpServerRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamMcpServer] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamMcpServer>> updateTeamMcpServer({ 
    required String accountId,
    required String serverId,
    required UpdateTeamMcpServerRequest updateTeamMcpServerRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/mcp-servers/{serverId}'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),).replaceAll('{' r'serverId' '}', Uri.encodeComponent(serverId.toString()),);
    final _options = Options(
      method: r'PATCH',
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
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(updateTeamMcpServerRequest);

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

    TeamMcpServer? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamMcpServer, TeamMcpServer>(rawData, 'TeamMcpServer', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamMcpServer>(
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

  /// Add or update a Team-Enabled Integration shared with Org members
  /// Upserts a Team-Enabled Integration by &#x60;(account_id, integration_key)&#x60; for an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [upsertTeamSharedIntegrationRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamSharedIntegration] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamSharedIntegration>> upsertTeamSharedIntegration({ 
    required String accountId,
    required UpsertTeamSharedIntegrationRequest upsertTeamSharedIntegrationRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/integrations'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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
      _bodyData = jsonEncode(upsertTeamSharedIntegrationRequest);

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

    TeamSharedIntegration? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamSharedIntegration, TeamSharedIntegration>(rawData, 'TeamSharedIntegration', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamSharedIntegration>(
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

  /// Add or update a Team Plugin shared with Org members
  /// Upserts a Team Plugin approved and shared across members of an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [upsertTeamSharedPluginRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamSharedPlugin] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamSharedPlugin>> upsertTeamSharedPlugin({ 
    required String accountId,
    required UpsertTeamSharedPluginRequest upsertTeamSharedPluginRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/plugins'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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
      _bodyData = jsonEncode(upsertTeamSharedPluginRequest);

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

    TeamSharedPlugin? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamSharedPlugin, TeamSharedPlugin>(rawData, 'TeamSharedPlugin', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamSharedPlugin>(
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

  /// Add or update a Team Skill shared with Org members
  /// Upserts a Team Skill shared across members of an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: team_permissions, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [accountId] - ULID of the organization account.
  /// * [upsertTeamSharedSkillRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamSharedSkill] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamSharedSkill>> upsertTeamSharedSkill({ 
    required String accountId,
    required UpsertTeamSharedSkillRequest upsertTeamSharedSkillRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/accounts/{accountId}/permissions/skills'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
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
      _bodyData = jsonEncode(upsertTeamSharedSkillRequest);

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

    TeamSharedSkill? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamSharedSkill, TeamSharedSkill>(rawData, 'TeamSharedSkill', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamSharedSkill>(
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
