//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'package:dio/dio.dart';
import 'package:hugo_api/src/auth/api_key_auth.dart';
import 'package:hugo_api/src/auth/basic_auth.dart';
import 'package:hugo_api/src/auth/bearer_auth.dart';
import 'package:hugo_api/src/auth/oauth.dart';
import 'package:hugo_api/src/api/accounts_api.dart';
import 'package:hugo_api/src/api/addresses_api.dart';
import 'package:hugo_api/src/api/apikeys_api.dart';
import 'package:hugo_api/src/api/approvals_api.dart';
import 'package:hugo_api/src/api/assignments_api.dart';
import 'package:hugo_api/src/api/attachments_api.dart';
import 'package:hugo_api/src/api/audit_api.dart';
import 'package:hugo_api/src/api/auth_api.dart';
import 'package:hugo_api/src/api/billing_api.dart';
import 'package:hugo_api/src/api/blobs_api.dart';
import 'package:hugo_api/src/api/boards_api.dart';
import 'package:hugo_api/src/api/bots_api.dart';
import 'package:hugo_api/src/api/browser_api.dart';
import 'package:hugo_api/src/api/calendar_api.dart';
import 'package:hugo_api/src/api/channels_api.dart';
import 'package:hugo_api/src/api/computerctl_api.dart';
import 'package:hugo_api/src/api/computers_api.dart';
import 'package:hugo_api/src/api/conversations_api.dart';
import 'package:hugo_api/src/api/credentials_api.dart';
import 'package:hugo_api/src/api/devices_api.dart';
import 'package:hugo_api/src/api/dms_api.dart';
import 'package:hugo_api/src/api/entitlements_api.dart';
import 'package:hugo_api/src/api/events_api.dart';
import 'package:hugo_api/src/api/health_api.dart';
import 'package:hugo_api/src/api/hooks_api.dart';
import 'package:hugo_api/src/api/inference_api.dart';
import 'package:hugo_api/src/api/knowledge_api.dart';
import 'package:hugo_api/src/api/kv_api.dart';
import 'package:hugo_api/src/api/mcp_api.dart';
import 'package:hugo_api/src/api/mcpgateway_api.dart';
import 'package:hugo_api/src/api/me_api.dart';
import 'package:hugo_api/src/api/memory_api.dart';
import 'package:hugo_api/src/api/models_api.dart';
import 'package:hugo_api/src/api/notifications_api.dart';
import 'package:hugo_api/src/api/oidc_api.dart';
import 'package:hugo_api/src/api/platform_api.dart';
import 'package:hugo_api/src/api/plugins_api.dart';
import 'package:hugo_api/src/api/policies_api.dart';
import 'package:hugo_api/src/api/prompts_api.dart';
import 'package:hugo_api/src/api/public_api.dart';
import 'package:hugo_api/src/api/push_api.dart';
import 'package:hugo_api/src/api/registry_api.dart';
import 'package:hugo_api/src/api/research_api.dart';
import 'package:hugo_api/src/api/routines_api.dart';
import 'package:hugo_api/src/api/runs_api.dart';
import 'package:hugo_api/src/api/scim_api.dart';
import 'package:hugo_api/src/api/showcase_api.dart';
import 'package:hugo_api/src/api/signin_api.dart';
import 'package:hugo_api/src/api/skills_api.dart';
import 'package:hugo_api/src/api/storage_api.dart';
import 'package:hugo_api/src/api/teach_api.dart';
import 'package:hugo_api/src/api/tokens_api.dart';
import 'package:hugo_api/src/api/transfers_api.dart';
import 'package:hugo_api/src/api/tunnel_api.dart';

class HugoApi {
  static const String basePath = r'https://hugo.localtest.me';

  final Dio dio;
  HugoApi({
    Dio? dio,
    String? basePathOverride,
    List<Interceptor>? interceptors,
  })  : 
        this.dio = dio ??
            Dio(BaseOptions(
              baseUrl: basePathOverride ?? basePath,
              connectTimeout: const Duration(milliseconds: 5000),
              receiveTimeout: const Duration(milliseconds: 3000),
            )) {
    if (interceptors == null) {
      this.dio.interceptors.addAll([
        OAuthInterceptor(),
        BasicAuthInterceptor(),
        BearerAuthInterceptor(),
        ApiKeyAuthInterceptor(),
      ]);
    } else {
      this.dio.interceptors.addAll(interceptors);
    }
  }

  void setOAuthToken(String name, String token) {
    if (this.dio.interceptors.any((i) => i is OAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((i) => i is OAuthInterceptor) as OAuthInterceptor).tokens[name] = token;
    }
  }

  /// Removes the OAuth token associated with the given [name].
  ///
  /// If no [OAuthInterceptor] is registered or no token exists for the given
  /// [name], this method has no effect.
  void removeOAuthToken(String name) {
    if (this.dio.interceptors.any((i) => i is OAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((i) => i is OAuthInterceptor) as OAuthInterceptor).tokens.remove(name);
    }
  }

  void setBearerAuth(String name, String token) {
    if (this.dio.interceptors.any((i) => i is BearerAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((i) => i is BearerAuthInterceptor) as BearerAuthInterceptor).tokens[name] = token;
    }
  }

  /// Removes the bearer authentication token associated with the given [name].
  ///
  /// If no [BearerAuthInterceptor] is registered or no token exists for the
  /// given [name], this method has no effect.
  void removeBearerAuth(String name) {
    if (this.dio.interceptors.any((i) => i is BearerAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((i) => i is BearerAuthInterceptor) as BearerAuthInterceptor).tokens.remove(name);
    }
  }

  void setBasicAuth(String name, String username, String password) {
    if (this.dio.interceptors.any((i) => i is BasicAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((i) => i is BasicAuthInterceptor) as BasicAuthInterceptor).authInfo[name] = BasicAuthInfo(username, password);
    }
  }

  /// Removes the basic authentication credentials associated with the given [name].
  ///
  /// If no [BasicAuthInterceptor] is registered or no credentials exist for the
  /// given [name], this method has no effect.
  void removeBasicAuth(String name) {
    if (this.dio.interceptors.any((i) => i is BasicAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((i) => i is BasicAuthInterceptor) as BasicAuthInterceptor).authInfo.remove(name);
    }
  }

  void setApiKey(String name, String apiKey) {
    if (this.dio.interceptors.any((i) => i is ApiKeyAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((element) => element is ApiKeyAuthInterceptor) as ApiKeyAuthInterceptor).apiKeys[name] = apiKey;
    }
  }

  /// Removes the API key associated with the given [name].
  ///
  /// If no [ApiKeyAuthInterceptor] is registered or no API key exists for the
  /// given [name], this method has no effect.
  void removeApiKey(String name) {
    if (this.dio.interceptors.any((i) => i is ApiKeyAuthInterceptor)) {
      (this.dio.interceptors.firstWhere((element) => element is ApiKeyAuthInterceptor) as ApiKeyAuthInterceptor).apiKeys.remove(name);
    }
  }

  /// Get AccountsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  AccountsApi getAccountsApi() {
    return AccountsApi(dio);
  }

  /// Get AddressesApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  AddressesApi getAddressesApi() {
    return AddressesApi(dio);
  }

  /// Get ApikeysApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ApikeysApi getApikeysApi() {
    return ApikeysApi(dio);
  }

  /// Get ApprovalsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ApprovalsApi getApprovalsApi() {
    return ApprovalsApi(dio);
  }

  /// Get AssignmentsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  AssignmentsApi getAssignmentsApi() {
    return AssignmentsApi(dio);
  }

  /// Get AttachmentsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  AttachmentsApi getAttachmentsApi() {
    return AttachmentsApi(dio);
  }

  /// Get AuditApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  AuditApi getAuditApi() {
    return AuditApi(dio);
  }

  /// Get AuthApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  AuthApi getAuthApi() {
    return AuthApi(dio);
  }

  /// Get BillingApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  BillingApi getBillingApi() {
    return BillingApi(dio);
  }

  /// Get BlobsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  BlobsApi getBlobsApi() {
    return BlobsApi(dio);
  }

  /// Get BoardsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  BoardsApi getBoardsApi() {
    return BoardsApi(dio);
  }

  /// Get BotsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  BotsApi getBotsApi() {
    return BotsApi(dio);
  }

  /// Get BrowserApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  BrowserApi getBrowserApi() {
    return BrowserApi(dio);
  }

  /// Get CalendarApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  CalendarApi getCalendarApi() {
    return CalendarApi(dio);
  }

  /// Get ChannelsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ChannelsApi getChannelsApi() {
    return ChannelsApi(dio);
  }

  /// Get ComputerctlApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ComputerctlApi getComputerctlApi() {
    return ComputerctlApi(dio);
  }

  /// Get ComputersApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ComputersApi getComputersApi() {
    return ComputersApi(dio);
  }

  /// Get ConversationsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ConversationsApi getConversationsApi() {
    return ConversationsApi(dio);
  }

  /// Get CredentialsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  CredentialsApi getCredentialsApi() {
    return CredentialsApi(dio);
  }

  /// Get DevicesApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  DevicesApi getDevicesApi() {
    return DevicesApi(dio);
  }

  /// Get DmsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  DmsApi getDmsApi() {
    return DmsApi(dio);
  }

  /// Get EntitlementsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  EntitlementsApi getEntitlementsApi() {
    return EntitlementsApi(dio);
  }

  /// Get EventsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  EventsApi getEventsApi() {
    return EventsApi(dio);
  }

  /// Get HealthApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  HealthApi getHealthApi() {
    return HealthApi(dio);
  }

  /// Get HooksApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  HooksApi getHooksApi() {
    return HooksApi(dio);
  }

  /// Get InferenceApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  InferenceApi getInferenceApi() {
    return InferenceApi(dio);
  }

  /// Get KnowledgeApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  KnowledgeApi getKnowledgeApi() {
    return KnowledgeApi(dio);
  }

  /// Get KvApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  KvApi getKvApi() {
    return KvApi(dio);
  }

  /// Get McpApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  McpApi getMcpApi() {
    return McpApi(dio);
  }

  /// Get McpgatewayApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  McpgatewayApi getMcpgatewayApi() {
    return McpgatewayApi(dio);
  }

  /// Get MeApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  MeApi getMeApi() {
    return MeApi(dio);
  }

  /// Get MemoryApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  MemoryApi getMemoryApi() {
    return MemoryApi(dio);
  }

  /// Get ModelsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ModelsApi getModelsApi() {
    return ModelsApi(dio);
  }

  /// Get NotificationsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  NotificationsApi getNotificationsApi() {
    return NotificationsApi(dio);
  }

  /// Get OidcApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  OidcApi getOidcApi() {
    return OidcApi(dio);
  }

  /// Get PlatformApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  PlatformApi getPlatformApi() {
    return PlatformApi(dio);
  }

  /// Get PluginsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  PluginsApi getPluginsApi() {
    return PluginsApi(dio);
  }

  /// Get PoliciesApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  PoliciesApi getPoliciesApi() {
    return PoliciesApi(dio);
  }

  /// Get PromptsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  PromptsApi getPromptsApi() {
    return PromptsApi(dio);
  }

  /// Get PublicApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  PublicApi getPublicApi() {
    return PublicApi(dio);
  }

  /// Get PushApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  PushApi getPushApi() {
    return PushApi(dio);
  }

  /// Get RegistryApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  RegistryApi getRegistryApi() {
    return RegistryApi(dio);
  }

  /// Get ResearchApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ResearchApi getResearchApi() {
    return ResearchApi(dio);
  }

  /// Get RoutinesApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  RoutinesApi getRoutinesApi() {
    return RoutinesApi(dio);
  }

  /// Get RunsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  RunsApi getRunsApi() {
    return RunsApi(dio);
  }

  /// Get ScimApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ScimApi getScimApi() {
    return ScimApi(dio);
  }

  /// Get ShowcaseApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  ShowcaseApi getShowcaseApi() {
    return ShowcaseApi(dio);
  }

  /// Get SigninApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  SigninApi getSigninApi() {
    return SigninApi(dio);
  }

  /// Get SkillsApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  SkillsApi getSkillsApi() {
    return SkillsApi(dio);
  }

  /// Get StorageApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  StorageApi getStorageApi() {
    return StorageApi(dio);
  }

  /// Get TeachApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  TeachApi getTeachApi() {
    return TeachApi(dio);
  }

  /// Get TokensApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  TokensApi getTokensApi() {
    return TokensApi(dio);
  }

  /// Get TransfersApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  TransfersApi getTransfersApi() {
    return TransfersApi(dio);
  }

  /// Get TunnelApi instance, base route and serializer can be overridden by a given but be careful,
  /// by doing that all interceptors will not be executed
  TunnelApi getTunnelApi() {
    return TunnelApi(dio);
  }
}
