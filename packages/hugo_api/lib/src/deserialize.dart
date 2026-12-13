import 'package:hugo_api/src/model/account.dart';
import 'package:hugo_api/src/model/api_key.dart';
import 'package:hugo_api/src/model/api_key_created.dart';
import 'package:hugo_api/src/model/api_key_list.dart';
import 'package:hugo_api/src/model/approval.dart';
import 'package:hugo_api/src/model/audit_event.dart';
import 'package:hugo_api/src/model/audit_event_export.dart';
import 'package:hugo_api/src/model/blob.dart';
import 'package:hugo_api/src/model/bot.dart';
import 'package:hugo_api/src/model/bot_grant.dart';
import 'package:hugo_api/src/model/bot_skill_attachment.dart';
import 'package:hugo_api/src/model/browser_backend.dart';
import 'package:hugo_api/src/model/browser_backend_test_result.dart';
import 'package:hugo_api/src/model/browser_routing_policy.dart';
import 'package:hugo_api/src/model/browser_routing_preview_request.dart';
import 'package:hugo_api/src/model/browser_routing_preview_response.dart';
import 'package:hugo_api/src/model/browser_routing_rule.dart';
import 'package:hugo_api/src/model/channel.dart';
import 'package:hugo_api/src/model/computer.dart';
import 'package:hugo_api/src/model/conversation.dart';
import 'package:hugo_api/src/model/create_api_key_request.dart';
import 'package:hugo_api/src/model/create_browser_backend_request.dart';
import 'package:hugo_api/src/model/create_credential_request.dart';
import 'package:hugo_api/src/model/credential.dart';
import 'package:hugo_api/src/model/credential_list.dart';
import 'package:hugo_api/src/model/device.dart';
import 'package:hugo_api/src/model/device_link_approve_request.dart';
import 'package:hugo_api/src/model/device_link_approve_response.dart';
import 'package:hugo_api/src/model/device_link_poll_response.dart';
import 'package:hugo_api/src/model/device_link_start_response.dart';
import 'package:hugo_api/src/model/discovered_integration.dart';
import 'package:hugo_api/src/model/entitlement_limits.dart';
import 'package:hugo_api/src/model/entitlement_override_entry.dart';
import 'package:hugo_api/src/model/entitlement_usage.dart';
import 'package:hugo_api/src/model/entitlements.dart';
import 'package:hugo_api/src/model/fleet_report.dart';
import 'package:hugo_api/src/model/fleet_service_row.dart';
import 'package:hugo_api/src/model/health_info.dart';
import 'package:hugo_api/src/model/integration_decision_request.dart';
import 'package:hugo_api/src/model/integration_decision_response.dart';
import 'package:hugo_api/src/model/integration_discover_request.dart';
import 'package:hugo_api/src/model/integration_discover_response.dart';
import 'package:hugo_api/src/model/integration_domain_policy.dart';
import 'package:hugo_api/src/model/integration_template.dart';
import 'package:hugo_api/src/model/known_connector_directory_entry.dart';
import 'package:hugo_api/src/model/list_approvals200_response.dart';
import 'package:hugo_api/src/model/list_audit_events200_response.dart';
import 'package:hugo_api/src/model/list_bots200_response.dart';
import 'package:hugo_api/src/model/list_browser_backends200_response.dart';
import 'package:hugo_api/src/model/list_channels200_response.dart';
import 'package:hugo_api/src/model/list_computer_files200_response.dart';
import 'package:hugo_api/src/model/list_computers200_response.dart';
import 'package:hugo_api/src/model/list_conversations200_response.dart';
import 'package:hugo_api/src/model/list_devices200_response.dart';
import 'package:hugo_api/src/model/list_domain_policies200_response.dart';
import 'package:hugo_api/src/model/list_inference_models200_response.dart';
import 'package:hugo_api/src/model/list_installed_plugins200_response.dart';
import 'package:hugo_api/src/model/list_known_directory200_response.dart';
import 'package:hugo_api/src/model/list_mcp_servers200_response.dart';
import 'package:hugo_api/src/model/list_mcp_tools200_response.dart';
import 'package:hugo_api/src/model/list_members200_response.dart';
import 'package:hugo_api/src/model/list_memory_files200_response.dart';
import 'package:hugo_api/src/model/list_oidc_providers200_response.dart';
import 'package:hugo_api/src/model/list_plans200_response.dart';
import 'package:hugo_api/src/model/list_policy_rules200_response.dart';
import 'package:hugo_api/src/model/list_routines200_response.dart';
import 'package:hugo_api/src/model/list_sign_in_requests200_response.dart';
import 'package:hugo_api/src/model/list_skill_files200_response.dart';
import 'package:hugo_api/src/model/list_skill_revisions200_response.dart';
import 'package:hugo_api/src/model/list_skills200_response.dart';
import 'package:hugo_api/src/model/list_top20_integrations200_response.dart';
import 'package:hugo_api/src/model/list_usage200_response.dart';
import 'package:hugo_api/src/model/mcp_o_auth_callback_result.dart';
import 'package:hugo_api/src/model/mcp_o_auth_start_response.dart';
import 'package:hugo_api/src/model/mcp_parse_draft.dart';
import 'package:hugo_api/src/model/mcp_parse_response.dart';
import 'package:hugo_api/src/model/mcp_server.dart';
import 'package:hugo_api/src/model/mcp_test_result.dart';
import 'package:hugo_api/src/model/mcp_tool.dart';
import 'package:hugo_api/src/model/me.dart';
import 'package:hugo_api/src/model/member_allocation.dart';
import 'package:hugo_api/src/model/memory_file.dart';
import 'package:hugo_api/src/model/model_selection.dart';
import 'package:hugo_api/src/model/my_permissions.dart';
import 'package:hugo_api/src/model/oidc_provider.dart';
import 'package:hugo_api/src/model/permission_pair.dart';
import 'package:hugo_api/src/model/plan.dart';
import 'package:hugo_api/src/model/plugin_install.dart';
import 'package:hugo_api/src/model/policy_rule.dart';
import 'package:hugo_api/src/model/policy_rule_input.dart';
import 'package:hugo_api/src/model/policy_rules_put_input.dart';
import 'package:hugo_api/src/model/policy_rules_put_result.dart';
import 'package:hugo_api/src/model/policy_test_action.dart';
import 'package:hugo_api/src/model/policy_test_input.dart';
import 'package:hugo_api/src/model/policy_test_result.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/push_token.dart';
import 'package:hugo_api/src/model/put_browser_routing_request.dart';
import 'package:hugo_api/src/model/put_credential_grants_request.dart';
import 'package:hugo_api/src/model/put_entitlement_overrides_request.dart';
import 'package:hugo_api/src/model/put_integration_domain_policy_request.dart';
import 'package:hugo_api/src/model/register_push_token_request.dart';
import 'package:hugo_api/src/model/registry_plugin.dart';
import 'package:hugo_api/src/model/rotate_credential_request.dart';
import 'package:hugo_api/src/model/routine.dart';
import 'package:hugo_api/src/model/run.dart';
import 'package:hugo_api/src/model/run_usage_bucket.dart';
import 'package:hugo_api/src/model/run_usage_item.dart';
import 'package:hugo_api/src/model/run_usage_receipt.dart';
import 'package:hugo_api/src/model/search_registry200_response.dart';
import 'package:hugo_api/src/model/sign_in_request.dart';
import 'package:hugo_api/src/model/skill.dart';
import 'package:hugo_api/src/model/skill_create_request.dart';
import 'package:hugo_api/src/model/skill_file.dart';
import 'package:hugo_api/src/model/skill_file_content.dart';
import 'package:hugo_api/src/model/skill_file_delete_response.dart';
import 'package:hugo_api/src/model/skill_file_input.dart';
import 'package:hugo_api/src/model/skill_file_put_request.dart';
import 'package:hugo_api/src/model/skill_file_put_response.dart';
import 'package:hugo_api/src/model/skill_import_request.dart';
import 'package:hugo_api/src/model/skill_import_response.dart';
import 'package:hugo_api/src/model/skill_put_request.dart';
import 'package:hugo_api/src/model/skill_revision.dart';
import 'package:hugo_api/src/model/skill_rollback_request.dart';
import 'package:hugo_api/src/model/skill_script_approval.dart';
import 'package:hugo_api/src/model/skill_script_approval_request.dart';
import 'package:hugo_api/src/model/skill_script_approval_summary.dart';
import 'package:hugo_api/src/model/skill_test_request.dart';
import 'package:hugo_api/src/model/skill_test_response.dart';
import 'package:hugo_api/src/model/skill_test_script_status.dart';
import 'package:hugo_api/src/model/teach_session.dart';
import 'package:hugo_api/src/model/update_browser_backend_request.dart';
import 'package:hugo_api/src/model/update_credential_request.dart';
import 'package:hugo_api/src/model/usage_token_counts.dart';
import 'package:hugo_api/src/model/webhook_endpoint.dart';

final _regList = RegExp(r'^List<(.*)>$');
final _regSet = RegExp(r'^Set<(.*)>$');
final _regMap = RegExp(r'^Map<String,(.*)>$');

  ReturnType deserialize<ReturnType, BaseType>(dynamic value, String targetType, {bool growable= true}) {
      switch (targetType) {
        case 'String':
          return '$value' as ReturnType;
        case 'int':
          return (value is int ? value : int.parse('$value')) as ReturnType;
        case 'bool':
          if (value is bool) {
            return value as ReturnType;
          }
          final valueString = '$value'.toLowerCase();
          return (valueString == 'true' || valueString == '1') as ReturnType;
        case 'double':
          return (value is double ? value : double.parse('$value')) as ReturnType;
        case 'Object':
        case 'Object?':
        case 'dynamic':
          return value as ReturnType;
        case 'Map<String, Object?>':
        case 'Map<String, dynamic>':
          if (value is Map) {
            return Map<String, Object?>.fromEntries(
              value.entries.map((entry) => MapEntry('${entry.key}', entry.value)),
            ) as ReturnType;
          }
          break;
        case 'Account':
          return Account.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ApiKey':
          return ApiKey.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ApiKeyCreated':
          return ApiKeyCreated.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ApiKeyList':
          return ApiKeyList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Approval':
          return Approval.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AuditEvent':
          return AuditEvent.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AuditEventExport':
          return AuditEventExport.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Blob':
          return Blob.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Bot':
          return Bot.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotGrant':
          return BotGrant.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotSkillAttachment':
          return BotSkillAttachment.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserBackend':
          return BrowserBackend.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserBackendHealthState':
          
          
        case 'BrowserBackendKind':
          
          
        case 'BrowserBackendTestResult':
          return BrowserBackendTestResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserCredentialSource':
          
          
        case 'BrowserOfflineFallback':
          
          
        case 'BrowserRoutingMode':
          
          
        case 'BrowserRoutingPolicy':
          return BrowserRoutingPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRoutingPreviewRequest':
          return BrowserRoutingPreviewRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRoutingPreviewResponse':
          return BrowserRoutingPreviewResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRoutingRule':
          return BrowserRoutingRule.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRunsOn':
          
          
        case 'BrowserScreenshotMode':
          
          
        case 'BrowserTier':
          
          
        case 'Channel':
          return Channel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Computer':
          return Computer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Conversation':
          return Conversation.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateApiKeyRequest':
          return CreateApiKeyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateBrowserBackendRequest':
          return CreateBrowserBackendRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateCredentialRequest':
          return CreateCredentialRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Credential':
          return Credential.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CredentialKind':
          
          
        case 'CredentialList':
          return CredentialList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CredentialScope':
          
          
        case 'Device':
          return Device.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkApproveRequest':
          return DeviceLinkApproveRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkApproveResponse':
          return DeviceLinkApproveResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkPollResponse':
          return DeviceLinkPollResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkStartResponse':
          return DeviceLinkStartResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DiscoveredIntegration':
          return DiscoveredIntegration.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementLimits':
          return EntitlementLimits.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementOverrideEntry':
          return EntitlementOverrideEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementUsage':
          return EntitlementUsage.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Entitlements':
          return Entitlements.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'FleetReport':
          return FleetReport.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'FleetServiceRow':
          return FleetServiceRow.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'HealthInfo':
          return HealthInfo.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'IntegrationDecisionRequest':
          return IntegrationDecisionRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'IntegrationDecisionResponse':
          return IntegrationDecisionResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'IntegrationDiscoverRequest':
          return IntegrationDiscoverRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'IntegrationDiscoverResponse':
          return IntegrationDiscoverResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'IntegrationDomainPolicy':
          return IntegrationDomainPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'IntegrationTemplate':
          return IntegrationTemplate.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KnownConnectorDirectoryEntry':
          return KnownConnectorDirectoryEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListApprovals200Response':
          return ListApprovals200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListAuditEvents200Response':
          return ListAuditEvents200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListBots200Response':
          return ListBots200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListBrowserBackends200Response':
          return ListBrowserBackends200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListChannels200Response':
          return ListChannels200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListComputerFiles200Response':
          return ListComputerFiles200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListComputers200Response':
          return ListComputers200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListConversations200Response':
          return ListConversations200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListDevices200Response':
          return ListDevices200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListDomainPolicies200Response':
          return ListDomainPolicies200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListInferenceModels200Response':
          return ListInferenceModels200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListInstalledPlugins200Response':
          return ListInstalledPlugins200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListKnownDirectory200Response':
          return ListKnownDirectory200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMcpServers200Response':
          return ListMcpServers200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMcpTools200Response':
          return ListMcpTools200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMembers200Response':
          return ListMembers200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMemoryFiles200Response':
          return ListMemoryFiles200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListOidcProviders200Response':
          return ListOidcProviders200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListPlans200Response':
          return ListPlans200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListPolicyRules200Response':
          return ListPolicyRules200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListRoutines200Response':
          return ListRoutines200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListSignInRequests200Response':
          return ListSignInRequests200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListSkillFiles200Response':
          return ListSkillFiles200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListSkillRevisions200Response':
          return ListSkillRevisions200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListSkills200Response':
          return ListSkills200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListTop20Integrations200Response':
          return ListTop20Integrations200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListUsage200Response':
          return ListUsage200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpOAuthCallbackResult':
          return McpOAuthCallbackResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpOAuthStartResponse':
          return McpOAuthStartResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpParseDraft':
          return McpParseDraft.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpParseResponse':
          return McpParseResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpServer':
          return McpServer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpTestResult':
          return McpTestResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpTool':
          return McpTool.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Me':
          return Me.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MemberAllocation':
          return MemberAllocation.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MemoryFile':
          return MemoryFile.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ModelSelection':
          return ModelSelection.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MyPermissions':
          return MyPermissions.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'OidcProvider':
          return OidcProvider.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PermissionPair':
          return PermissionPair.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Plan':
          return Plan.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PluginInstall':
          return PluginInstall.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PolicyRule':
          return PolicyRule.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PolicyRuleInput':
          return PolicyRuleInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PolicyRulesPutInput':
          return PolicyRulesPutInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PolicyRulesPutResult':
          return PolicyRulesPutResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PolicyTestAction':
          return PolicyTestAction.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PolicyTestInput':
          return PolicyTestInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PolicyTestResult':
          return PolicyTestResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Problem':
          return Problem.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PushToken':
          return PushToken.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutBrowserRoutingRequest':
          return PutBrowserRoutingRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutCredentialGrantsRequest':
          return PutCredentialGrantsRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutEntitlementOverridesRequest':
          return PutEntitlementOverridesRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutIntegrationDomainPolicyRequest':
          return PutIntegrationDomainPolicyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RegisterPushTokenRequest':
          return RegisterPushTokenRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RegistryPlugin':
          return RegistryPlugin.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RotateCredentialRequest':
          return RotateCredentialRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Routine':
          return Routine.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Run':
          return Run.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunUsageBucket':
          return RunUsageBucket.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunUsageItem':
          return RunUsageItem.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunUsageReceipt':
          return RunUsageReceipt.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SearchRegistry200Response':
          return SearchRegistry200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignInRequest':
          return SignInRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Skill':
          return Skill.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillCreateRequest':
          return SkillCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillFile':
          return SkillFile.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillFileContent':
          return SkillFileContent.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillFileDeleteResponse':
          return SkillFileDeleteResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillFileInput':
          return SkillFileInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillFilePutRequest':
          return SkillFilePutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillFilePutResponse':
          return SkillFilePutResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillImportRequest':
          return SkillImportRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillImportResponse':
          return SkillImportResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillPutRequest':
          return SkillPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillRevision':
          return SkillRevision.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillRollbackRequest':
          return SkillRollbackRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillScriptApproval':
          return SkillScriptApproval.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillScriptApprovalRequest':
          return SkillScriptApprovalRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillScriptApprovalSummary':
          return SkillScriptApprovalSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillTestRequest':
          return SkillTestRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillTestResponse':
          return SkillTestResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SkillTestScriptStatus':
          return SkillTestScriptStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeachSession':
          return TeachSession.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateBrowserBackendRequest':
          return UpdateBrowserBackendRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateCredentialRequest':
          return UpdateCredentialRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UsageTokenCounts':
          return UsageTokenCounts.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'WebhookEndpoint':
          return WebhookEndpoint.fromJson(value as Map<String, dynamic>) as ReturnType;
        default:
          RegExpMatch? match;

          if (value is List && (match = _regList.firstMatch(targetType)) != null) {
            targetType = match![1]!; // ignore: parameter_assignments
            return value
              .map<BaseType>((dynamic v) => deserialize<BaseType, BaseType>(v, targetType, growable: growable))
              .toList(growable: growable) as ReturnType;
          }
          if (value is Iterable && (match = _regSet.firstMatch(targetType)) != null) {
            targetType = match![1]!; // ignore: parameter_assignments
            return value
              .map<BaseType>((dynamic v) => deserialize<BaseType, BaseType>(v, targetType, growable: growable))
              .toSet() as ReturnType;
          }
          if (value is Map && (match = _regMap.firstMatch(targetType)) != null) {
            targetType = match![1]!.trim(); // ignore: parameter_assignments
            return Map<String, BaseType>.fromIterables(
              value.keys.map((dynamic k) => '$k'),
              value.values.map((dynamic v) => deserialize<BaseType, BaseType>(v, targetType, growable: growable)),
            ) as ReturnType;
          }
          break;
    }
    throw Exception('Cannot deserialize');
  }