import 'package:hugo_api/src/model/account.dart';
import 'package:hugo_api/src/model/api_key.dart';
import 'package:hugo_api/src/model/api_key_created.dart';
import 'package:hugo_api/src/model/api_key_list.dart';
import 'package:hugo_api/src/model/approval.dart';
import 'package:hugo_api/src/model/audit_event.dart';
import 'package:hugo_api/src/model/audit_event_export.dart';
import 'package:hugo_api/src/model/balance.dart';
import 'package:hugo_api/src/model/billing_budget_response.dart';
import 'package:hugo_api/src/model/billing_webhook_result.dart';
import 'package:hugo_api/src/model/blob.dart';
import 'package:hugo_api/src/model/bot.dart';
import 'package:hugo_api/src/model/channel.dart';
import 'package:hugo_api/src/model/checkout_request.dart';
import 'package:hugo_api/src/model/checkout_session.dart';
import 'package:hugo_api/src/model/computer.dart';
import 'package:hugo_api/src/model/conversation.dart';
import 'package:hugo_api/src/model/create_api_key_request.dart';
import 'package:hugo_api/src/model/device.dart';
import 'package:hugo_api/src/model/fleet_report.dart';
import 'package:hugo_api/src/model/fleet_service_row.dart';
import 'package:hugo_api/src/model/health_info.dart';
import 'package:hugo_api/src/model/inference_model.dart';
import 'package:hugo_api/src/model/invoice.dart';
import 'package:hugo_api/src/model/list_approvals200_response.dart';
import 'package:hugo_api/src/model/list_audit_events200_response.dart';
import 'package:hugo_api/src/model/list_bots200_response.dart';
import 'package:hugo_api/src/model/list_channels200_response.dart';
import 'package:hugo_api/src/model/list_computer_files200_response.dart';
import 'package:hugo_api/src/model/list_computers200_response.dart';
import 'package:hugo_api/src/model/list_conversations200_response.dart';
import 'package:hugo_api/src/model/list_devices200_response.dart';
import 'package:hugo_api/src/model/list_inference_models200_response.dart';
import 'package:hugo_api/src/model/list_installed_plugins200_response.dart';
import 'package:hugo_api/src/model/list_invoices200_response.dart';
import 'package:hugo_api/src/model/list_mcp_servers200_response.dart';
import 'package:hugo_api/src/model/list_members200_response.dart';
import 'package:hugo_api/src/model/list_memory_files200_response.dart';
import 'package:hugo_api/src/model/list_oidc_providers200_response.dart';
import 'package:hugo_api/src/model/list_plans200_response.dart';
import 'package:hugo_api/src/model/list_policy_rules200_response.dart';
import 'package:hugo_api/src/model/list_price_list200_response.dart';
import 'package:hugo_api/src/model/list_routines200_response.dart';
import 'package:hugo_api/src/model/list_sign_in_requests200_response.dart';
import 'package:hugo_api/src/model/list_skills200_response.dart';
import 'package:hugo_api/src/model/list_usage200_response.dart';
import 'package:hugo_api/src/model/mcp_server.dart';
import 'package:hugo_api/src/model/me.dart';
import 'package:hugo_api/src/model/memory_file.dart';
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
import 'package:hugo_api/src/model/price_list_entry.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/push_token.dart';
import 'package:hugo_api/src/model/put_billing_budget_request.dart';
import 'package:hugo_api/src/model/register_push_token_request.dart';
import 'package:hugo_api/src/model/registry_plugin.dart';
import 'package:hugo_api/src/model/routine.dart';
import 'package:hugo_api/src/model/run.dart';
import 'package:hugo_api/src/model/run_usage_bucket.dart';
import 'package:hugo_api/src/model/run_usage_item.dart';
import 'package:hugo_api/src/model/run_usage_receipt.dart';
import 'package:hugo_api/src/model/search_registry200_response.dart';
import 'package:hugo_api/src/model/sign_in_request.dart';
import 'package:hugo_api/src/model/skill.dart';
import 'package:hugo_api/src/model/teach_session.dart';
import 'package:hugo_api/src/model/usage_budget.dart';
import 'package:hugo_api/src/model/usage_export.dart';
import 'package:hugo_api/src/model/usage_summary.dart';
import 'package:hugo_api/src/model/usage_summary_group.dart';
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
        case 'Balance':
          return Balance.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BillingBudgetResponse':
          return BillingBudgetResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BillingWebhookResult':
          return BillingWebhookResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Blob':
          return Blob.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Bot':
          return Bot.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Channel':
          return Channel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CheckoutRequest':
          return CheckoutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CheckoutSession':
          return CheckoutSession.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Computer':
          return Computer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Conversation':
          return Conversation.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateApiKeyRequest':
          return CreateApiKeyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Device':
          return Device.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'FleetReport':
          return FleetReport.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'FleetServiceRow':
          return FleetServiceRow.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'HealthInfo':
          return HealthInfo.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'InferenceModel':
          return InferenceModel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Invoice':
          return Invoice.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListApprovals200Response':
          return ListApprovals200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListAuditEvents200Response':
          return ListAuditEvents200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListBots200Response':
          return ListBots200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'ListInferenceModels200Response':
          return ListInferenceModels200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListInstalledPlugins200Response':
          return ListInstalledPlugins200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListInvoices200Response':
          return ListInvoices200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMcpServers200Response':
          return ListMcpServers200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'ListPriceList200Response':
          return ListPriceList200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListRoutines200Response':
          return ListRoutines200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListSignInRequests200Response':
          return ListSignInRequests200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListSkills200Response':
          return ListSkills200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListUsage200Response':
          return ListUsage200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpServer':
          return McpServer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Me':
          return Me.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MemoryFile':
          return MemoryFile.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'PriceListEntry':
          return PriceListEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Problem':
          return Problem.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PushToken':
          return PushToken.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutBillingBudgetRequest':
          return PutBillingBudgetRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RegisterPushTokenRequest':
          return RegisterPushTokenRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RegistryPlugin':
          return RegistryPlugin.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'TeachSession':
          return TeachSession.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UsageBudget':
          return UsageBudget.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UsageExport':
          return UsageExport.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UsageSummary':
          return UsageSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UsageSummaryGroup':
          return UsageSummaryGroup.fromJson(value as Map<String, dynamic>) as ReturnType;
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