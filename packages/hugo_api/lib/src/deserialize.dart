import 'package:hugo_api/src/model/account.dart';
import 'package:hugo_api/src/model/account_model_policy.dart';
import 'package:hugo_api/src/model/account_model_policy_bundle.dart';
import 'package:hugo_api/src/model/account_policy_rule_summary.dart';
import 'package:hugo_api/src/model/account_resource_bot.dart';
import 'package:hugo_api/src/model/account_summary.dart';
import 'package:hugo_api/src/model/add_attachment_request.dart';
import 'package:hugo_api/src/model/address_directory.dart';
import 'package:hugo_api/src/model/address_directory_entry.dart';
import 'package:hugo_api/src/model/address_kind.dart';
import 'package:hugo_api/src/model/address_resolution.dart';
import 'package:hugo_api/src/model/agent_endpoint.dart';
import 'package:hugo_api/src/model/aggregate_team_limits.dart';
import 'package:hugo_api/src/model/api_key.dart';
import 'package:hugo_api/src/model/api_key_created.dart';
import 'package:hugo_api/src/model/api_key_list.dart';
import 'package:hugo_api/src/model/app_auth_callback_mode.dart';
import 'package:hugo_api/src/model/app_auth_client_kind.dart';
import 'package:hugo_api/src/model/app_auth_handoff_complete_request.dart';
import 'package:hugo_api/src/model/app_auth_handoff_complete_response.dart';
import 'package:hugo_api/src/model/app_auth_handoff_exchange_request.dart';
import 'package:hugo_api/src/model/app_auth_handoff_start_request.dart';
import 'package:hugo_api/src/model/app_auth_handoff_start_response.dart';
import 'package:hugo_api/src/model/approval.dart';
import 'package:hugo_api/src/model/approve_knowledge_proposal_request.dart';
import 'package:hugo_api/src/model/artifact_ref.dart';
import 'package:hugo_api/src/model/assignment.dart';
import 'package:hugo_api/src/model/assignment_board_columns.dart';
import 'package:hugo_api/src/model/assignment_list_response.dart';
import 'package:hugo_api/src/model/assignment_party.dart';
import 'package:hugo_api/src/model/attachment.dart';
import 'package:hugo_api/src/model/attachment_direction.dart';
import 'package:hugo_api/src/model/attachment_list.dart';
import 'package:hugo_api/src/model/attachment_role.dart';
import 'package:hugo_api/src/model/attachment_source.dart';
import 'package:hugo_api/src/model/audit_event.dart';
import 'package:hugo_api/src/model/audit_event_export.dart';
import 'package:hugo_api/src/model/available_models_response.dart';
import 'package:hugo_api/src/model/balance.dart';
import 'package:hugo_api/src/model/billing_budget_response.dart';
import 'package:hugo_api/src/model/billing_webhook_result.dart';
import 'package:hugo_api/src/model/blob.dart';
import 'package:hugo_api/src/model/board.dart';
import 'package:hugo_api/src/model/board_author_kind.dart';
import 'package:hugo_api/src/model/board_bot_access.dart';
import 'package:hugo_api/src/model/board_bot_wake.dart';
import 'package:hugo_api/src/model/board_create_request.dart';
import 'package:hugo_api/src/model/board_guards.dart';
import 'package:hugo_api/src/model/board_join_pending.dart';
import 'package:hugo_api/src/model/board_join_request.dart';
import 'package:hugo_api/src/model/board_list.dart';
import 'package:hugo_api/src/model/board_member.dart';
import 'package:hugo_api/src/model/board_member_kind.dart';
import 'package:hugo_api/src/model/board_member_list.dart';
import 'package:hugo_api/src/model/board_member_mode.dart';
import 'package:hugo_api/src/model/board_moderation.dart';
import 'package:hugo_api/src/model/board_moderation_action.dart';
import 'package:hugo_api/src/model/board_notify_level.dart';
import 'package:hugo_api/src/model/board_post.dart';
import 'package:hugo_api/src/model/board_post_create_request.dart';
import 'package:hugo_api/src/model/board_post_delivery.dart';
import 'package:hugo_api/src/model/board_post_list.dart';
import 'package:hugo_api/src/model/board_post_moderate_request.dart';
import 'package:hugo_api/src/model/board_post_moderation_action.dart';
import 'package:hugo_api/src/model/board_posting.dart';
import 'package:hugo_api/src/model/board_subscription_put_request.dart';
import 'package:hugo_api/src/model/board_tier.dart';
import 'package:hugo_api/src/model/board_topic.dart';
import 'package:hugo_api/src/model/board_topic_create_request.dart';
import 'package:hugo_api/src/model/board_topic_kind.dart';
import 'package:hugo_api/src/model/board_topic_list.dart';
import 'package:hugo_api/src/model/board_topic_moderate_request.dart';
import 'package:hugo_api/src/model/board_topic_state.dart';
import 'package:hugo_api/src/model/board_topic_update_request.dart';
import 'package:hugo_api/src/model/board_update_request.dart';
import 'package:hugo_api/src/model/board_visibility.dart';
import 'package:hugo_api/src/model/bot.dart';
import 'package:hugo_api/src/model/bot_grant.dart';
import 'package:hugo_api/src/model/bot_identity.dart';
import 'package:hugo_api/src/model/bot_identity_put_request.dart';
import 'package:hugo_api/src/model/bot_owner_put_request.dart';
import 'package:hugo_api/src/model/bot_peer_policy.dart';
import 'package:hugo_api/src/model/bot_peer_policy_put_request.dart';
import 'package:hugo_api/src/model/bot_skill_attachment.dart';
import 'package:hugo_api/src/model/bot_task.dart';
import 'package:hugo_api/src/model/bot_task_kind.dart';
import 'package:hugo_api/src/model/bot_task_list.dart';
import 'package:hugo_api/src/model/browser_backend.dart';
import 'package:hugo_api/src/model/browser_backend_health_state.dart';
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_backend_test_result.dart';
import 'package:hugo_api/src/model/browser_credential_source.dart';
import 'package:hugo_api/src/model/browser_offline_fallback.dart';
import 'package:hugo_api/src/model/browser_routing_mode.dart';
import 'package:hugo_api/src/model/browser_routing_policy.dart';
import 'package:hugo_api/src/model/browser_routing_preview_request.dart';
import 'package:hugo_api/src/model/browser_routing_preview_response.dart';
import 'package:hugo_api/src/model/browser_routing_rule.dart';
import 'package:hugo_api/src/model/browser_runs_on.dart';
import 'package:hugo_api/src/model/browser_screenshot_mode.dart';
import 'package:hugo_api/src/model/browser_tier.dart';
import 'package:hugo_api/src/model/byok_key_status.dart';
import 'package:hugo_api/src/model/byok_provider.dart';
import 'package:hugo_api/src/model/calendar_cancel_request.dart';
import 'package:hugo_api/src/model/calendar_event.dart';
import 'package:hugo_api/src/model/calendar_event_create_request.dart';
import 'package:hugo_api/src/model/calendar_event_kind.dart';
import 'package:hugo_api/src/model/calendar_event_list.dart';
import 'package:hugo_api/src/model/calendar_event_source.dart';
import 'package:hugo_api/src/model/calendar_event_status.dart';
import 'package:hugo_api/src/model/calendar_event_update_request.dart';
import 'package:hugo_api/src/model/calendar_event_writable_kind.dart';
import 'package:hugo_api/src/model/calendar_now.dart';
import 'package:hugo_api/src/model/cancel_assignment_request.dart';
import 'package:hugo_api/src/model/change_my_password_request.dart';
import 'package:hugo_api/src/model/channel.dart';
import 'package:hugo_api/src/model/channel_member.dart';
import 'package:hugo_api/src/model/checkout_request.dart';
import 'package:hugo_api/src/model/checkout_session.dart';
import 'package:hugo_api/src/model/choose_account_request.dart';
import 'package:hugo_api/src/model/chooser_account.dart';
import 'package:hugo_api/src/model/chooser_challenge.dart';
import 'package:hugo_api/src/model/clear_local_cache_request.dart';
import 'package:hugo_api/src/model/clear_local_cache_result.dart';
import 'package:hugo_api/src/model/client_platform.dart';
import 'package:hugo_api/src/model/client_version_policy.dart';
import 'package:hugo_api/src/model/computer.dart';
import 'package:hugo_api/src/model/computer_browser_restart_response.dart';
import 'package:hugo_api/src/model/computer_control.dart';
import 'package:hugo_api/src/model/computer_file_content.dart';
import 'package:hugo_api/src/model/computer_file_entry.dart';
import 'package:hugo_api/src/model/computer_file_write_response.dart';
import 'package:hugo_api/src/model/computer_process.dart';
import 'package:hugo_api/src/model/computer_process_kill_response.dart';
import 'package:hugo_api/src/model/connect_team_mcp_auth_request.dart';
import 'package:hugo_api/src/model/conversation.dart';
import 'package:hugo_api/src/model/create_api_key_request.dart';
import 'package:hugo_api/src/model/create_assignment_request.dart';
import 'package:hugo_api/src/model/create_browser_backend_request.dart';
import 'package:hugo_api/src/model/create_byok_key_request.dart';
import 'package:hugo_api/src/model/create_conversation_run_request.dart';
import 'package:hugo_api/src/model/create_credential_request.dart';
import 'package:hugo_api/src/model/create_jev_routing_profile_request.dart';
import 'package:hugo_api/src/model/create_model_profile_request.dart';
import 'package:hugo_api/src/model/create_platform_admin_request.dart';
import 'package:hugo_api/src/model/create_platform_plan_request.dart';
import 'package:hugo_api/src/model/create_platform_secret_request.dart';
import 'package:hugo_api/src/model/create_research_bundle_request.dart';
import 'package:hugo_api/src/model/create_run_transfer_request.dart';
import 'package:hugo_api/src/model/create_team_mcp_server_request.dart';
import 'package:hugo_api/src/model/create_user_byok_model_request.dart';
import 'package:hugo_api/src/model/credential.dart';
import 'package:hugo_api/src/model/credential_kind.dart';
import 'package:hugo_api/src/model/credential_list.dart';
import 'package:hugo_api/src/model/credential_scope.dart';
import 'package:hugo_api/src/model/delivery_target.dart';
import 'package:hugo_api/src/model/device.dart';
import 'package:hugo_api/src/model/device_daily_metric_point.dart';
import 'package:hugo_api/src/model/device_details_response.dart';
import 'package:hugo_api/src/model/device_history_event.dart';
import 'package:hugo_api/src/model/device_link_approve_request.dart';
import 'package:hugo_api/src/model/device_link_approve_response.dart';
import 'package:hugo_api/src/model/device_link_poll_response.dart';
import 'package:hugo_api/src/model/device_link_start_response.dart';
import 'package:hugo_api/src/model/device_task_summary.dart';
import 'package:hugo_api/src/model/direct_message.dart';
import 'package:hugo_api/src/model/direct_message_close_request.dart';
import 'package:hugo_api/src/model/direct_message_entry.dart';
import 'package:hugo_api/src/model/direct_message_entry_list.dart';
import 'package:hugo_api/src/model/direct_message_intent.dart';
import 'package:hugo_api/src/model/direct_message_list.dart';
import 'package:hugo_api/src/model/direct_message_open_request.dart';
import 'package:hugo_api/src/model/direct_message_open_response.dart';
import 'package:hugo_api/src/model/direct_message_reply.dart';
import 'package:hugo_api/src/model/direct_message_send_request.dart';
import 'package:hugo_api/src/model/direct_message_send_response.dart';
import 'package:hugo_api/src/model/direct_message_status.dart';
import 'package:hugo_api/src/model/discovered_integration.dart';
import 'package:hugo_api/src/model/effective_model_policy.dart';
import 'package:hugo_api/src/model/entitlement_limits.dart';
import 'package:hugo_api/src/model/entitlement_member_usage_summary.dart';
import 'package:hugo_api/src/model/entitlement_override_entry.dart';
import 'package:hugo_api/src/model/entitlement_usage.dart';
import 'package:hugo_api/src/model/entitlement_usage_trend_point.dart';
import 'package:hugo_api/src/model/entitlement_usage_trends_response.dart';
import 'package:hugo_api/src/model/entitlements.dart';
import 'package:hugo_api/src/model/event.dart';
import 'package:hugo_api/src/model/event_stream_error_frame.dart';
import 'package:hugo_api/src/model/event_stream_subscribe_frame.dart';
import 'package:hugo_api/src/model/event_stream_subscribed_frame.dart';
import 'package:hugo_api/src/model/event_stream_unsubscribe_frame.dart';
import 'package:hugo_api/src/model/fleet_report.dart';
import 'package:hugo_api/src/model/fleet_service_row.dart';
import 'package:hugo_api/src/model/gatherer_note.dart';
import 'package:hugo_api/src/model/gatherer_source.dart';
import 'package:hugo_api/src/model/health_info.dart';
import 'package:hugo_api/src/model/inference_model.dart';
import 'package:hugo_api/src/model/inference_routing_plane.dart';
import 'package:hugo_api/src/model/inference_tier_kind.dart';
import 'package:hugo_api/src/model/integration_decision_request.dart';
import 'package:hugo_api/src/model/integration_decision_response.dart';
import 'package:hugo_api/src/model/integration_discover_request.dart';
import 'package:hugo_api/src/model/integration_discover_response.dart';
import 'package:hugo_api/src/model/integration_domain_policy.dart';
import 'package:hugo_api/src/model/integration_template.dart';
import 'package:hugo_api/src/model/invoice.dart';
import 'package:hugo_api/src/model/jev_completion_billing_source.dart';
import 'package:hugo_api/src/model/jev_decide_request.dart';
import 'package:hugo_api/src/model/jev_decide_response.dart';
import 'package:hugo_api/src/model/jev_dip_metrics_summary.dart';
import 'package:hugo_api/src/model/jev_key_source.dart';
import 'package:hugo_api/src/model/jev_max_cost_tier.dart';
import 'package:hugo_api/src/model/jev_platform_profile_availability.dart';
import 'package:hugo_api/src/model/jev_profile_scope.dart';
import 'package:hugo_api/src/model/jev_prompt_complexity_tier.dart';
import 'package:hugo_api/src/model/jev_prompt_signals.dart';
import 'package:hugo_api/src/model/jev_reasoning_tier.dart';
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:hugo_api/src/model/jev_routing_profile_list_response.dart';
import 'package:hugo_api/src/model/jev_routing_rules.dart';
import 'package:hugo_api/src/model/jev_selection_mode.dart';
import 'package:hugo_api/src/model/kill_computer_process_request.dart';
import 'package:hugo_api/src/model/knowledge_entry.dart';
import 'package:hugo_api/src/model/knowledge_entry_list.dart';
import 'package:hugo_api/src/model/knowledge_layer.dart';
import 'package:hugo_api/src/model/knowledge_revision.dart';
import 'package:hugo_api/src/model/knowledge_revision_list.dart';
import 'package:hugo_api/src/model/knowledge_status.dart';
import 'package:hugo_api/src/model/known_connector_directory_entry.dart';
import 'package:hugo_api/src/model/known_directory_entry.dart';
import 'package:hugo_api/src/model/kv_bot_namespace.dart';
import 'package:hugo_api/src/model/kv_entry.dart';
import 'package:hugo_api/src/model/kv_entry_list.dart';
import 'package:hugo_api/src/model/kv_namespace.dart';
import 'package:hugo_api/src/model/kv_provenance.dart';
import 'package:hugo_api/src/model/kv_put_request.dart';
import 'package:hugo_api/src/model/kv_value_type.dart';
import 'package:hugo_api/src/model/linked_auth_method.dart';
import 'package:hugo_api/src/model/linked_auth_method_list.dart';
import 'package:hugo_api/src/model/list_approvals200_response.dart';
import 'package:hugo_api/src/model/list_audit_events200_response.dart';
import 'package:hugo_api/src/model/list_bots200_response.dart';
import 'package:hugo_api/src/model/list_browser_backends200_response.dart';
import 'package:hugo_api/src/model/list_channels200_response.dart';
import 'package:hugo_api/src/model/list_computer_files200_response.dart';
import 'package:hugo_api/src/model/list_computer_processes200_response.dart';
import 'package:hugo_api/src/model/list_computers200_response.dart';
import 'package:hugo_api/src/model/list_conversations200_response.dart';
import 'package:hugo_api/src/model/list_devices200_response.dart';
import 'package:hugo_api/src/model/list_domain_policies200_response.dart';
import 'package:hugo_api/src/model/list_inference_models200_response.dart';
import 'package:hugo_api/src/model/list_installed_plugins200_response.dart';
import 'package:hugo_api/src/model/list_invoices200_response.dart';
import 'package:hugo_api/src/model/list_known_directory200_response.dart';
import 'package:hugo_api/src/model/list_mcp_servers200_response.dart';
import 'package:hugo_api/src/model/list_mcp_tools200_response.dart';
import 'package:hugo_api/src/model/list_members200_response.dart';
import 'package:hugo_api/src/model/list_memory_files200_response.dart';
import 'package:hugo_api/src/model/list_memory_journal200_response.dart';
import 'package:hugo_api/src/model/list_mfa_site_policies200_response.dart';
import 'package:hugo_api/src/model/list_plans200_response.dart';
import 'package:hugo_api/src/model/list_policy_rules200_response.dart';
import 'package:hugo_api/src/model/list_price_list200_response.dart';
import 'package:hugo_api/src/model/list_routines200_response.dart';
import 'package:hugo_api/src/model/list_showcase_templates200_response.dart';
import 'package:hugo_api/src/model/list_sign_in_requests200_response.dart';
import 'package:hugo_api/src/model/list_skill_files200_response.dart';
import 'package:hugo_api/src/model/list_skill_revisions200_response.dart';
import 'package:hugo_api/src/model/list_skills200_response.dart';
import 'package:hugo_api/src/model/list_top20_integrations200_response.dart';
import 'package:hugo_api/src/model/list_usage200_response.dart';
import 'package:hugo_api/src/model/login_request.dart';
import 'package:hugo_api/src/model/logout_request.dart';
import 'package:hugo_api/src/model/mcp_gateway.dart';
import 'package:hugo_api/src/model/mcp_gateway_error.dart';
import 'package:hugo_api/src/model/mcp_gateway_request.dart';
import 'package:hugo_api/src/model/mcp_o_auth_callback_result.dart';
import 'package:hugo_api/src/model/mcp_o_auth_start_response.dart';
import 'package:hugo_api/src/model/mcp_parse_draft.dart';
import 'package:hugo_api/src/model/mcp_parse_response.dart';
import 'package:hugo_api/src/model/mcp_server.dart';
import 'package:hugo_api/src/model/mcp_test_result.dart';
import 'package:hugo_api/src/model/mcp_tool.dart';
import 'package:hugo_api/src/model/me.dart';
import 'package:hugo_api/src/model/member_allocation.dart';
import 'package:hugo_api/src/model/member_team_mcp_server.dart';
import 'package:hugo_api/src/model/member_team_mcp_server_list.dart';
import 'package:hugo_api/src/model/memory_file.dart';
import 'package:hugo_api/src/model/memory_journal_entry.dart';
import 'package:hugo_api/src/model/mfa_site_policy.dart';
import 'package:hugo_api/src/model/mfa_site_policy_input.dart';
import 'package:hugo_api/src/model/model_complexity.dart';
import 'package:hugo_api/src/model/model_cost_tier.dart';
import 'package:hugo_api/src/model/model_decision_source.dart';
import 'package:hugo_api/src/model/model_lock_mode.dart';
import 'package:hugo_api/src/model/model_profile.dart';
import 'package:hugo_api/src/model/model_profile_list.dart';
import 'package:hugo_api/src/model/model_profile_scope.dart';
import 'package:hugo_api/src/model/model_provider_scope.dart';
import 'package:hugo_api/src/model/model_reasoning_effort.dart';
import 'package:hugo_api/src/model/model_routing_mode.dart';
import 'package:hugo_api/src/model/model_selection.dart';
import 'package:hugo_api/src/model/my_jev_routing_config.dart';
import 'package:hugo_api/src/model/my_permissions.dart';
import 'package:hugo_api/src/model/notification_delivery.dart';
import 'package:hugo_api/src/model/notification_delivery_status.dart';
import 'package:hugo_api/src/model/notification_endpoint.dart';
import 'package:hugo_api/src/model/notification_endpoint_kind.dart';
import 'package:hugo_api/src/model/notification_endpoint_list.dart';
import 'package:hugo_api/src/model/notification_message.dart';
import 'package:hugo_api/src/model/notification_message_list.dart';
import 'package:hugo_api/src/model/notification_preferences.dart';
import 'package:hugo_api/src/model/notification_priority.dart';
import 'package:hugo_api/src/model/notification_scope.dart';
import 'package:hugo_api/src/model/oidc_provider.dart';
import 'package:hugo_api/src/model/oidc_provider_activation_result.dart';
import 'package:hugo_api/src/model/oidc_provider_create_request.dart';
import 'package:hugo_api/src/model/oidc_provider_list.dart';
import 'package:hugo_api/src/model/oidc_provider_preset.dart';
import 'package:hugo_api/src/model/oidc_provider_test_result.dart';
import 'package:hugo_api/src/model/oidc_provider_update_request.dart';
import 'package:hugo_api/src/model/open_tunnel426_response.dart';
import 'package:hugo_api/src/model/password_login_request.dart';
import 'package:hugo_api/src/model/password_updated.dart';
import 'package:hugo_api/src/model/peer_delivery.dart';
import 'package:hugo_api/src/model/peer_grant.dart';
import 'package:hugo_api/src/model/peer_grant_status.dart';
import 'package:hugo_api/src/model/peer_inbound_mode.dart';
import 'package:hugo_api/src/model/peer_request.dart';
import 'package:hugo_api/src/model/peer_request_channel.dart';
import 'package:hugo_api/src/model/peer_request_decision.dart';
import 'package:hugo_api/src/model/peer_request_decision_request.dart';
import 'package:hugo_api/src/model/peer_request_list.dart';
import 'package:hugo_api/src/model/peer_request_status.dart';
import 'package:hugo_api/src/model/per_member_limits.dart';
import 'package:hugo_api/src/model/per_user_budget_config.dart';
import 'package:hugo_api/src/model/per_user_budget_member_status.dart';
import 'package:hugo_api/src/model/per_user_budget_response.dart';
import 'package:hugo_api/src/model/permission_pair.dart';
import 'package:hugo_api/src/model/pin_storage_object_request.dart';
import 'package:hugo_api/src/model/pipeline_config.dart';
import 'package:hugo_api/src/model/pipeline_outcome.dart';
import 'package:hugo_api/src/model/pipeline_prompt_release.dart';
import 'package:hugo_api/src/model/pipeline_prompt_release_list_response.dart';
import 'package:hugo_api/src/model/pipeline_prompt_stage.dart';
import 'package:hugo_api/src/model/pipeline_stage_trace.dart';
import 'package:hugo_api/src/model/plan.dart';
import 'package:hugo_api/src/model/platform_admin_list_response.dart';
import 'package:hugo_api/src/model/platform_admin_record.dart';
import 'package:hugo_api/src/model/platform_audit_event.dart';
import 'package:hugo_api/src/model/platform_audit_event_export.dart';
import 'package:hugo_api/src/model/platform_audit_event_list.dart';
import 'package:hugo_api/src/model/platform_bifrost_circuit_breaker.dart';
import 'package:hugo_api/src/model/platform_bifrost_config.dart';
import 'package:hugo_api/src/model/platform_bifrost_model.dart';
import 'package:hugo_api/src/model/platform_bifrost_model_list.dart';
import 'package:hugo_api/src/model/platform_bifrost_overview.dart';
import 'package:hugo_api/src/model/platform_bifrost_provider.dart';
import 'package:hugo_api/src/model/platform_bifrost_provider_list_response.dart';
import 'package:hugo_api/src/model/platform_bifrost_routing_policy.dart';
import 'package:hugo_api/src/model/platform_bifrost_status.dart';
import 'package:hugo_api/src/model/platform_config_validation_result.dart';
import 'package:hugo_api/src/model/platform_inference_metering_summary.dart';
import 'package:hugo_api/src/model/platform_jev_overview.dart';
import 'package:hugo_api/src/model/platform_jev_settings.dart';
import 'package:hugo_api/src/model/platform_maintenance_state.dart';
import 'package:hugo_api/src/model/platform_onboarding_settings.dart';
import 'package:hugo_api/src/model/platform_onboarding_settings_update_request.dart';
import 'package:hugo_api/src/model/platform_org.dart';
import 'package:hugo_api/src/model/platform_org_create_request.dart';
import 'package:hugo_api/src/model/platform_org_list.dart';
import 'package:hugo_api/src/model/platform_org_update_request.dart';
import 'package:hugo_api/src/model/platform_otel_config.dart';
import 'package:hugo_api/src/model/platform_otel_revision_summary.dart';
import 'package:hugo_api/src/model/platform_otel_status.dart';
import 'package:hugo_api/src/model/platform_otel_validation_error.dart';
import 'package:hugo_api/src/model/platform_plan.dart';
import 'package:hugo_api/src/model/platform_plan_billing_interval.dart';
import 'package:hugo_api/src/model/platform_plan_kind.dart';
import 'package:hugo_api/src/model/platform_plan_list_response.dart';
import 'package:hugo_api/src/model/platform_plan_quotas.dart';
import 'package:hugo_api/src/model/platform_plan_status.dart';
import 'package:hugo_api/src/model/platform_secret_external_status.dart';
import 'package:hugo_api/src/model/platform_secret_list_response.dart';
import 'package:hugo_api/src/model/platform_secret_metadata.dart';
import 'package:hugo_api/src/model/platform_token_policy.dart';
import 'package:hugo_api/src/model/platform_token_policy_list.dart';
import 'package:hugo_api/src/model/platform_token_policy_put_request.dart';
import 'package:hugo_api/src/model/platform_user.dart';
import 'package:hugo_api/src/model/platform_user_create_request.dart';
import 'package:hugo_api/src/model/platform_user_invite.dart';
import 'package:hugo_api/src/model/platform_user_invite_create_request.dart';
import 'package:hugo_api/src/model/platform_user_invite_list.dart';
import 'package:hugo_api/src/model/platform_user_invite_update_request.dart';
import 'package:hugo_api/src/model/platform_user_list.dart';
import 'package:hugo_api/src/model/platform_user_membership_assign_request.dart';
import 'package:hugo_api/src/model/platform_user_update_request.dart';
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
import 'package:hugo_api/src/model/promote_knowledge_entry_request.dart';
import 'package:hugo_api/src/model/prompt_block.dart';
import 'package:hugo_api/src/model/prompt_effective_slot.dart';
import 'package:hugo_api/src/model/prompt_hints.dart';
import 'package:hugo_api/src/model/prompt_layer.dart';
import 'package:hugo_api/src/model/prompt_merge_mode.dart';
import 'package:hugo_api/src/model/prompt_model_role.dart';
import 'package:hugo_api/src/model/prompt_override.dart';
import 'package:hugo_api/src/model/prompt_override_create_request.dart';
import 'package:hugo_api/src/model/prompt_override_list.dart';
import 'package:hugo_api/src/model/prompt_override_revert_request.dart';
import 'package:hugo_api/src/model/prompt_override_revision.dart';
import 'package:hugo_api/src/model/prompt_override_revision_list.dart';
import 'package:hugo_api/src/model/prompt_override_status.dart';
import 'package:hugo_api/src/model/prompt_override_update_request.dart';
import 'package:hugo_api/src/model/prompt_placement.dart';
import 'package:hugo_api/src/model/prompt_preview_request.dart';
import 'package:hugo_api/src/model/prompt_preview_response.dart';
import 'package:hugo_api/src/model/prompt_scenario.dart';
import 'package:hugo_api/src/model/prompt_scope_kind.dart';
import 'package:hugo_api/src/model/prompt_side_call_trace.dart';
import 'package:hugo_api/src/model/prompt_slot.dart';
import 'package:hugo_api/src/model/prompt_slot_group.dart';
import 'package:hugo_api/src/model/prompt_slot_list.dart';
import 'package:hugo_api/src/model/prompt_slot_var.dart';
import 'package:hugo_api/src/model/prompt_stage.dart';
import 'package:hugo_api/src/model/prompt_var_trust.dart';
import 'package:hugo_api/src/model/public_auth_provider.dart';
import 'package:hugo_api/src/model/public_auth_provider_list.dart';
import 'package:hugo_api/src/model/public_changelog_entry.dart';
import 'package:hugo_api/src/model/public_client_channel.dart';
import 'package:hugo_api/src/model/public_client_download.dart';
import 'package:hugo_api/src/model/public_client_release.dart';
import 'package:hugo_api/src/model/public_clients_catalog.dart';
import 'package:hugo_api/src/model/public_cloud_overall_status.dart';
import 'package:hugo_api/src/model/public_cloud_status.dart';
import 'package:hugo_api/src/model/public_connected_agents_summary.dart';
import 'package:hugo_api/src/model/public_corpus_info.dart';
import 'package:hugo_api/src/model/public_platform_links.dart';
import 'package:hugo_api/src/model/public_platform_status.dart';
import 'package:hugo_api/src/model/public_probed_summary.dart';
import 'package:hugo_api/src/model/public_service_health_status.dart';
import 'package:hugo_api/src/model/public_service_parity.dart';
import 'package:hugo_api/src/model/public_service_status.dart';
import 'package:hugo_api/src/model/publish_pipeline_prompt_request.dart';
import 'package:hugo_api/src/model/publisher_key_info.dart';
import 'package:hugo_api/src/model/push_token.dart';
import 'package:hugo_api/src/model/put_account_model_policy_request.dart';
import 'package:hugo_api/src/model/put_billing_budget_request.dart';
import 'package:hugo_api/src/model/put_browser_routing_request.dart';
import 'package:hugo_api/src/model/put_client_version_policy_request.dart';
import 'package:hugo_api/src/model/put_credential_grants_request.dart';
import 'package:hugo_api/src/model/put_entitlement_overrides_request.dart';
import 'package:hugo_api/src/model/put_integration_domain_policy_request.dart';
import 'package:hugo_api/src/model/put_knowledge_entry_request.dart';
import 'package:hugo_api/src/model/put_known_directory_entry_request.dart';
import 'package:hugo_api/src/model/put_per_user_budget_request.dart';
import 'package:hugo_api/src/model/put_plan_request.dart';
import 'package:hugo_api/src/model/put_platform_bifrost_models_request.dart';
import 'package:hugo_api/src/model/put_platform_bifrost_provider_secret_request.dart';
import 'package:hugo_api/src/model/put_platform_jev_settings_request.dart';
import 'package:hugo_api/src/model/put_platform_maintenance_request.dart';
import 'package:hugo_api/src/model/put_price_list_entry_request.dart';
import 'package:hugo_api/src/model/put_routine_attachments_request.dart';
import 'package:hugo_api/src/model/put_storage_policy_request.dart';
import 'package:hugo_api/src/model/put_team_inference_config_request.dart';
import 'package:hugo_api/src/model/put_team_jev_policy_request.dart';
import 'package:hugo_api/src/model/put_team_permissions_request.dart';
import 'package:hugo_api/src/model/reauth_decision.dart';
import 'package:hugo_api/src/model/reauth_request.dart';
import 'package:hugo_api/src/model/reauth_request_approve_request.dart';
import 'package:hugo_api/src/model/reauth_request_approve_response.dart';
import 'package:hugo_api/src/model/reauth_request_create_request.dart';
import 'package:hugo_api/src/model/reauth_request_create_response.dart';
import 'package:hugo_api/src/model/reauth_request_list.dart';
import 'package:hugo_api/src/model/reauth_request_poll_request.dart';
import 'package:hugo_api/src/model/reauth_request_poll_response.dart';
import 'package:hugo_api/src/model/reauth_status.dart';
import 'package:hugo_api/src/model/refresh_session_request.dart';
import 'package:hugo_api/src/model/register_push_token_request.dart';
import 'package:hugo_api/src/model/registry_listing.dart';
import 'package:hugo_api/src/model/registry_plugin.dart';
import 'package:hugo_api/src/model/registry_version_summary.dart';
import 'package:hugo_api/src/model/reject_knowledge_proposal_request.dart';
import 'package:hugo_api/src/model/reply_sentinel.dart';
import 'package:hugo_api/src/model/research_artifact_format.dart';
import 'package:hugo_api/src/model/research_bundle.dart';
import 'package:hugo_api/src/model/research_bundle_detail.dart';
import 'package:hugo_api/src/model/research_bundle_list.dart';
import 'package:hugo_api/src/model/research_contradiction.dart';
import 'package:hugo_api/src/model/research_note_confidence.dart';
import 'package:hugo_api/src/model/research_source_kind.dart';
import 'package:hugo_api/src/model/research_status.dart';
import 'package:hugo_api/src/model/restart_computer_browser_request.dart';
import 'package:hugo_api/src/model/restore_pipeline_prompt_request.dart';
import 'package:hugo_api/src/model/revoke_platform_secret_request.dart';
import 'package:hugo_api/src/model/rotate_byok_key_request.dart';
import 'package:hugo_api/src/model/rotate_credential_request.dart';
import 'package:hugo_api/src/model/rotate_platform_secret_request.dart';
import 'package:hugo_api/src/model/routine.dart';
import 'package:hugo_api/src/model/routine_run_output.dart';
import 'package:hugo_api/src/model/routine_run_steps_page.dart';
import 'package:hugo_api/src/model/routine_step.dart';
import 'package:hugo_api/src/model/routine_step_run.dart';
import 'package:hugo_api/src/model/routine_trigger.dart';
import 'package:hugo_api/src/model/run.dart';
import 'package:hugo_api/src/model/run_message_block.dart';
import 'package:hugo_api/src/model/run_prompt_pack.dart';
import 'package:hugo_api/src/model/run_task_name_put_request.dart';
import 'package:hugo_api/src/model/run_transfer.dart';
import 'package:hugo_api/src/model/run_transfer_batch.dart';
import 'package:hugo_api/src/model/run_transfer_list.dart';
import 'package:hugo_api/src/model/run_transfer_mode.dart';
import 'package:hugo_api/src/model/run_transfer_placement.dart';
import 'package:hugo_api/src/model/run_transfer_status.dart';
import 'package:hugo_api/src/model/run_usage_bucket.dart';
import 'package:hugo_api/src/model/run_usage_item.dart';
import 'package:hugo_api/src/model/run_usage_receipt.dart';
import 'package:hugo_api/src/model/scim_email.dart';
import 'package:hugo_api/src/model/scim_error.dart';
import 'package:hugo_api/src/model/scim_group.dart';
import 'package:hugo_api/src/model/scim_group_create_request.dart';
import 'package:hugo_api/src/model/scim_group_list_response.dart';
import 'package:hugo_api/src/model/scim_group_member.dart';
import 'package:hugo_api/src/model/scim_meta.dart';
import 'package:hugo_api/src/model/scim_name.dart';
import 'package:hugo_api/src/model/scim_patch_op.dart';
import 'package:hugo_api/src/model/scim_patch_operation.dart';
import 'package:hugo_api/src/model/scim_user.dart';
import 'package:hugo_api/src/model/scim_user_create_request.dart';
import 'package:hugo_api/src/model/scim_user_list_response.dart';
import 'package:hugo_api/src/model/search_registry200_response.dart';
import 'package:hugo_api/src/model/select_decision.dart';
import 'package:hugo_api/src/model/select_inference_model_request.dart';
import 'package:hugo_api/src/model/select_run_model_request.dart';
import 'package:hugo_api/src/model/selectable_model_catalog.dart';
import 'package:hugo_api/src/model/selection_candidate.dart';
import 'package:hugo_api/src/model/send_notification_request.dart';
import 'package:hugo_api/src/model/session.dart';
import 'package:hugo_api/src/model/settings_menu_item_capability.dart';
import 'package:hugo_api/src/model/showcase_bot.dart';
import 'package:hugo_api/src/model/showcase_channel.dart';
import 'package:hugo_api/src/model/showcase_grant.dart';
import 'package:hugo_api/src/model/showcase_outputs.dart';
import 'package:hugo_api/src/model/showcase_plan.dart';
import 'package:hugo_api/src/model/showcase_plan_request.dart';
import 'package:hugo_api/src/model/showcase_plan_step.dart';
import 'package:hugo_api/src/model/showcase_policy_rule.dart';
import 'package:hugo_api/src/model/showcase_prerequisite.dart';
import 'package:hugo_api/src/model/showcase_realm.dart';
import 'package:hugo_api/src/model/showcase_routine.dart';
import 'package:hugo_api/src/model/showcase_skill_ref.dart';
import 'package:hugo_api/src/model/showcase_step.dart';
import 'package:hugo_api/src/model/showcase_step_authz.dart';
import 'package:hugo_api/src/model/showcase_template.dart';
import 'package:hugo_api/src/model/showcase_template_summary.dart';
import 'package:hugo_api/src/model/showcase_tool_binding.dart';
import 'package:hugo_api/src/model/showcase_trigger.dart';
import 'package:hugo_api/src/model/showcase_variable.dart';
import 'package:hugo_api/src/model/showcase_website_copy.dart';
import 'package:hugo_api/src/model/sign_in_cancel_input.dart';
import 'package:hugo_api/src/model/sign_in_finish_input.dart';
import 'package:hugo_api/src/model/sign_in_mfa_code_input.dart';
import 'package:hugo_api/src/model/sign_in_mfa_code_result.dart';
import 'package:hugo_api/src/model/sign_in_request.dart';
import 'package:hugo_api/src/model/sign_in_take_over_input.dart';
import 'package:hugo_api/src/model/signup_request.dart';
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
import 'package:hugo_api/src/model/storage_category.dart';
import 'package:hugo_api/src/model/storage_category_usage.dart';
import 'package:hugo_api/src/model/storage_object.dart';
import 'package:hugo_api/src/model/storage_object_list.dart';
import 'package:hugo_api/src/model/storage_policy.dart';
import 'package:hugo_api/src/model/storage_summary.dart';
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:hugo_api/src/model/teach_draft.dart';
import 'package:hugo_api/src/model/teach_session.dart';
import 'package:hugo_api/src/model/team_byok_key.dart';
import 'package:hugo_api/src/model/team_byok_key_list.dart';
import 'package:hugo_api/src/model/team_inference_catalog_model.dart';
import 'package:hugo_api/src/model/team_inference_config.dart';
import 'package:hugo_api/src/model/team_jev_config.dart';
import 'package:hugo_api/src/model/team_mcp_server.dart';
import 'package:hugo_api/src/model/team_mcp_server_list.dart';
import 'package:hugo_api/src/model/team_permission_delete_result.dart';
import 'package:hugo_api/src/model/team_permissions_config.dart';
import 'package:hugo_api/src/model/team_prompts_policy_summary.dart';
import 'package:hugo_api/src/model/team_shared_integration.dart';
import 'package:hugo_api/src/model/team_shared_plugin.dart';
import 'package:hugo_api/src/model/team_shared_skill.dart';
import 'package:hugo_api/src/model/team_storage_policy_summary.dart';
import 'package:hugo_api/src/model/test_model_profile_request.dart';
import 'package:hugo_api/src/model/tiered_selectable_model.dart';
import 'package:hugo_api/src/model/token_class.dart';
import 'package:hugo_api/src/model/token_policy.dart';
import 'package:hugo_api/src/model/token_policy_list.dart';
import 'package:hugo_api/src/model/token_policy_put_request.dart';
import 'package:hugo_api/src/model/transfer_bot_tasks_request.dart';
import 'package:hugo_api/src/model/tunnel.dart';
import 'package:hugo_api/src/model/undo_knowledge_entry_request.dart';
import 'package:hugo_api/src/model/update_browser_backend_request.dart';
import 'package:hugo_api/src/model/update_credential_request.dart';
import 'package:hugo_api/src/model/update_jev_routing_profile_request.dart';
import 'package:hugo_api/src/model/update_model_profile_request.dart';
import 'package:hugo_api/src/model/update_org_limits_request.dart';
import 'package:hugo_api/src/model/update_platform_admin_request.dart';
import 'package:hugo_api/src/model/update_platform_plan_request.dart';
import 'package:hugo_api/src/model/update_team_mcp_server_request.dart';
import 'package:hugo_api/src/model/update_user_byok_model_request.dart';
import 'package:hugo_api/src/model/upsert_team_shared_integration_request.dart';
import 'package:hugo_api/src/model/upsert_team_shared_plugin_request.dart';
import 'package:hugo_api/src/model/upsert_team_shared_skill_request.dart';
import 'package:hugo_api/src/model/usage_budget.dart';
import 'package:hugo_api/src/model/usage_export.dart';
import 'package:hugo_api/src/model/usage_summary.dart';
import 'package:hugo_api/src/model/usage_summary_group.dart';
import 'package:hugo_api/src/model/usage_token_counts.dart';
import 'package:hugo_api/src/model/user_byok_key.dart';
import 'package:hugo_api/src/model/user_byok_key_list.dart';
import 'package:hugo_api/src/model/user_byok_model.dart';
import 'package:hugo_api/src/model/user_byok_model_list.dart';
import 'package:hugo_api/src/model/user_membership_summary.dart';
import 'package:hugo_api/src/model/user_profile.dart';
import 'package:hugo_api/src/model/user_profile_update_request.dart';
import 'package:hugo_api/src/model/user_token_list.dart';
import 'package:hugo_api/src/model/user_token_summary.dart';
import 'package:hugo_api/src/model/webhook_endpoint.dart';
import 'package:hugo_api/src/model/workspace_capabilities.dart';
import 'package:hugo_api/src/model/workspace_settings_menu_capabilities.dart';
import 'package:hugo_api/src/model/write_computer_file_request.dart';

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
        case 'AccountModelPolicy':
          return AccountModelPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AccountModelPolicyBundle':
          return AccountModelPolicyBundle.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AccountPolicyRuleSummary':
          return AccountPolicyRuleSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AccountResourceBot':
          return AccountResourceBot.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AccountSummary':
          return AccountSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AddAttachmentRequest':
          return AddAttachmentRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AddressDirectory':
          return AddressDirectory.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AddressDirectoryEntry':
          return AddressDirectoryEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AddressKind':
          if (value is AddressKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return AddressKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown AddressKind value: $value'),
          ) as ReturnType;
        case 'AddressResolution':
          return AddressResolution.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AgentEndpoint':
          return AgentEndpoint.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AggregateTeamLimits':
          return AggregateTeamLimits.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ApiKey':
          return ApiKey.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ApiKeyCreated':
          return ApiKeyCreated.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ApiKeyList':
          return ApiKeyList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AppAuthCallbackMode':
          if (value is AppAuthCallbackMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return AppAuthCallbackMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown AppAuthCallbackMode value: $value'),
          ) as ReturnType;
        case 'AppAuthClientKind':
          if (value is AppAuthClientKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return AppAuthClientKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown AppAuthClientKind value: $value'),
          ) as ReturnType;
        case 'AppAuthHandoffCompleteRequest':
          return AppAuthHandoffCompleteRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AppAuthHandoffCompleteResponse':
          return AppAuthHandoffCompleteResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AppAuthHandoffExchangeRequest':
          return AppAuthHandoffExchangeRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AppAuthHandoffStartRequest':
          return AppAuthHandoffStartRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AppAuthHandoffStartResponse':
          return AppAuthHandoffStartResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Approval':
          return Approval.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ApproveKnowledgeProposalRequest':
          return ApproveKnowledgeProposalRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ArtifactRef':
          return ArtifactRef.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Assignment':
          return Assignment.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AssignmentBoardColumns':
          return AssignmentBoardColumns.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AssignmentListResponse':
          return AssignmentListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AssignmentParty':
          return AssignmentParty.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Attachment':
          return Attachment.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AttachmentDirection':
          if (value is AttachmentDirection) {
            return value as ReturnType;
          }
          final raw = '$value';
          return AttachmentDirection.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown AttachmentDirection value: $value'),
          ) as ReturnType;
        case 'AttachmentList':
          return AttachmentList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AttachmentRole':
          if (value is AttachmentRole) {
            return value as ReturnType;
          }
          final raw = '$value';
          return AttachmentRole.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown AttachmentRole value: $value'),
          ) as ReturnType;
        case 'AttachmentSource':
          if (value is AttachmentSource) {
            return value as ReturnType;
          }
          final raw = '$value';
          return AttachmentSource.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown AttachmentSource value: $value'),
          ) as ReturnType;
        case 'AuditEvent':
          return AuditEvent.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AuditEventExport':
          return AuditEventExport.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'AvailableModelsResponse':
          return AvailableModelsResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Balance':
          return Balance.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BillingBudgetResponse':
          return BillingBudgetResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BillingWebhookResult':
          return BillingWebhookResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Blob':
          return Blob.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Board':
          return Board.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardAuthorKind':
          if (value is BoardAuthorKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardAuthorKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardAuthorKind value: $value'),
          ) as ReturnType;
        case 'BoardBotAccess':
          if (value is BoardBotAccess) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardBotAccess.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardBotAccess value: $value'),
          ) as ReturnType;
        case 'BoardBotWake':
          if (value is BoardBotWake) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardBotWake.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardBotWake value: $value'),
          ) as ReturnType;
        case 'BoardCreateRequest':
          return BoardCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardGuards':
          return BoardGuards.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardJoinPending':
          return BoardJoinPending.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardJoinRequest':
          return BoardJoinRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardList':
          return BoardList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardMember':
          return BoardMember.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardMemberKind':
          if (value is BoardMemberKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardMemberKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardMemberKind value: $value'),
          ) as ReturnType;
        case 'BoardMemberList':
          return BoardMemberList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardMemberMode':
          if (value is BoardMemberMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardMemberMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardMemberMode value: $value'),
          ) as ReturnType;
        case 'BoardModeration':
          if (value is BoardModeration) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardModeration.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardModeration value: $value'),
          ) as ReturnType;
        case 'BoardModerationAction':
          if (value is BoardModerationAction) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardModerationAction.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardModerationAction value: $value'),
          ) as ReturnType;
        case 'BoardNotifyLevel':
          if (value is BoardNotifyLevel) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardNotifyLevel.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardNotifyLevel value: $value'),
          ) as ReturnType;
        case 'BoardPost':
          return BoardPost.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardPostCreateRequest':
          return BoardPostCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardPostDelivery':
          if (value is BoardPostDelivery) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardPostDelivery.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardPostDelivery value: $value'),
          ) as ReturnType;
        case 'BoardPostList':
          return BoardPostList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardPostModerateRequest':
          return BoardPostModerateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardPostModerationAction':
          if (value is BoardPostModerationAction) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardPostModerationAction.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardPostModerationAction value: $value'),
          ) as ReturnType;
        case 'BoardPosting':
          if (value is BoardPosting) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardPosting.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardPosting value: $value'),
          ) as ReturnType;
        case 'BoardSubscriptionPutRequest':
          return BoardSubscriptionPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardTier':
          if (value is BoardTier) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardTier.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardTier value: $value'),
          ) as ReturnType;
        case 'BoardTopic':
          return BoardTopic.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardTopicCreateRequest':
          return BoardTopicCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardTopicKind':
          if (value is BoardTopicKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardTopicKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardTopicKind value: $value'),
          ) as ReturnType;
        case 'BoardTopicList':
          return BoardTopicList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardTopicModerateRequest':
          return BoardTopicModerateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardTopicState':
          if (value is BoardTopicState) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardTopicState.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardTopicState value: $value'),
          ) as ReturnType;
        case 'BoardTopicUpdateRequest':
          return BoardTopicUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardUpdateRequest':
          return BoardUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BoardVisibility':
          if (value is BoardVisibility) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BoardVisibility.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BoardVisibility value: $value'),
          ) as ReturnType;
        case 'Bot':
          return Bot.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotGrant':
          return BotGrant.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotIdentity':
          return BotIdentity.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotIdentityPutRequest':
          return BotIdentityPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotOwnerPutRequest':
          return BotOwnerPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotPeerPolicy':
          return BotPeerPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotPeerPolicyPutRequest':
          return BotPeerPolicyPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotSkillAttachment':
          return BotSkillAttachment.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotTask':
          return BotTask.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BotTaskKind':
          if (value is BotTaskKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BotTaskKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BotTaskKind value: $value'),
          ) as ReturnType;
        case 'BotTaskList':
          return BotTaskList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserBackend':
          return BrowserBackend.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserBackendHealthState':
          if (value is BrowserBackendHealthState) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserBackendHealthState.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserBackendHealthState value: $value'),
          ) as ReturnType;
        case 'BrowserBackendKind':
          if (value is BrowserBackendKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserBackendKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserBackendKind value: $value'),
          ) as ReturnType;
        case 'BrowserBackendTestResult':
          return BrowserBackendTestResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserCredentialSource':
          if (value is BrowserCredentialSource) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserCredentialSource.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserCredentialSource value: $value'),
          ) as ReturnType;
        case 'BrowserOfflineFallback':
          if (value is BrowserOfflineFallback) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserOfflineFallback.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserOfflineFallback value: $value'),
          ) as ReturnType;
        case 'BrowserRoutingMode':
          if (value is BrowserRoutingMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserRoutingMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserRoutingMode value: $value'),
          ) as ReturnType;
        case 'BrowserRoutingPolicy':
          return BrowserRoutingPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRoutingPreviewRequest':
          return BrowserRoutingPreviewRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRoutingPreviewResponse':
          return BrowserRoutingPreviewResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRoutingRule':
          return BrowserRoutingRule.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'BrowserRunsOn':
          if (value is BrowserRunsOn) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserRunsOn.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserRunsOn value: $value'),
          ) as ReturnType;
        case 'BrowserScreenshotMode':
          if (value is BrowserScreenshotMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserScreenshotMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserScreenshotMode value: $value'),
          ) as ReturnType;
        case 'BrowserTier':
          if (value is BrowserTier) {
            return value as ReturnType;
          }
          final raw = '$value';
          return BrowserTier.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown BrowserTier value: $value'),
          ) as ReturnType;
        case 'ByokKeyStatus':
          if (value is ByokKeyStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ByokKeyStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ByokKeyStatus value: $value'),
          ) as ReturnType;
        case 'ByokProvider':
          if (value is ByokProvider) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ByokProvider.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ByokProvider value: $value'),
          ) as ReturnType;
        case 'CalendarCancelRequest':
          return CalendarCancelRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CalendarEvent':
          return CalendarEvent.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CalendarEventCreateRequest':
          return CalendarEventCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CalendarEventKind':
          if (value is CalendarEventKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return CalendarEventKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown CalendarEventKind value: $value'),
          ) as ReturnType;
        case 'CalendarEventList':
          return CalendarEventList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CalendarEventSource':
          if (value is CalendarEventSource) {
            return value as ReturnType;
          }
          final raw = '$value';
          return CalendarEventSource.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown CalendarEventSource value: $value'),
          ) as ReturnType;
        case 'CalendarEventStatus':
          if (value is CalendarEventStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return CalendarEventStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown CalendarEventStatus value: $value'),
          ) as ReturnType;
        case 'CalendarEventUpdateRequest':
          return CalendarEventUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CalendarEventWritableKind':
          if (value is CalendarEventWritableKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return CalendarEventWritableKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown CalendarEventWritableKind value: $value'),
          ) as ReturnType;
        case 'CalendarNow':
          return CalendarNow.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CancelAssignmentRequest':
          return CancelAssignmentRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ChangeMyPasswordRequest':
          return ChangeMyPasswordRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Channel':
          return Channel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ChannelMember':
          return ChannelMember.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CheckoutRequest':
          return CheckoutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CheckoutSession':
          return CheckoutSession.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ChooseAccountRequest':
          return ChooseAccountRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ChooserAccount':
          return ChooserAccount.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ChooserChallenge':
          return ChooserChallenge.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ClearLocalCacheRequest':
          return ClearLocalCacheRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ClearLocalCacheResult':
          return ClearLocalCacheResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ClientPlatform':
          if (value is ClientPlatform) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ClientPlatform.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ClientPlatform value: $value'),
          ) as ReturnType;
        case 'ClientVersionPolicy':
          return ClientVersionPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Computer':
          return Computer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ComputerBrowserRestartResponse':
          return ComputerBrowserRestartResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ComputerControl':
          return ComputerControl.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ComputerFileContent':
          return ComputerFileContent.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ComputerFileEntry':
          return ComputerFileEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ComputerFileWriteResponse':
          return ComputerFileWriteResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ComputerProcess':
          return ComputerProcess.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ComputerProcessKillResponse':
          return ComputerProcessKillResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ConnectTeamMcpAuthRequest':
          return ConnectTeamMcpAuthRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Conversation':
          return Conversation.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateApiKeyRequest':
          return CreateApiKeyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateAssignmentRequest':
          return CreateAssignmentRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateBrowserBackendRequest':
          return CreateBrowserBackendRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateByokKeyRequest':
          return CreateByokKeyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateConversationRunRequest':
          return CreateConversationRunRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateCredentialRequest':
          return CreateCredentialRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateJevRoutingProfileRequest':
          return CreateJevRoutingProfileRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateModelProfileRequest':
          return CreateModelProfileRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreatePlatformAdminRequest':
          return CreatePlatformAdminRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreatePlatformPlanRequest':
          return CreatePlatformPlanRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreatePlatformSecretRequest':
          return CreatePlatformSecretRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateResearchBundleRequest':
          return CreateResearchBundleRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateRunTransferRequest':
          return CreateRunTransferRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateTeamMcpServerRequest':
          return CreateTeamMcpServerRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CreateUserByokModelRequest':
          return CreateUserByokModelRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Credential':
          return Credential.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CredentialKind':
          if (value is CredentialKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return CredentialKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown CredentialKind value: $value'),
          ) as ReturnType;
        case 'CredentialList':
          return CredentialList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'CredentialScope':
          if (value is CredentialScope) {
            return value as ReturnType;
          }
          final raw = '$value';
          return CredentialScope.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown CredentialScope value: $value'),
          ) as ReturnType;
        case 'DeliveryTarget':
          return DeliveryTarget.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Device':
          return Device.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceDailyMetricPoint':
          return DeviceDailyMetricPoint.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceDetailsResponse':
          return DeviceDetailsResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceHistoryEvent':
          return DeviceHistoryEvent.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkApproveRequest':
          return DeviceLinkApproveRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkApproveResponse':
          return DeviceLinkApproveResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkPollResponse':
          return DeviceLinkPollResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceLinkStartResponse':
          return DeviceLinkStartResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DeviceTaskSummary':
          return DeviceTaskSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessage':
          return DirectMessage.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageCloseRequest':
          return DirectMessageCloseRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageEntry':
          return DirectMessageEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageEntryList':
          return DirectMessageEntryList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageIntent':
          if (value is DirectMessageIntent) {
            return value as ReturnType;
          }
          final raw = '$value';
          return DirectMessageIntent.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown DirectMessageIntent value: $value'),
          ) as ReturnType;
        case 'DirectMessageList':
          return DirectMessageList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageOpenRequest':
          return DirectMessageOpenRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageOpenResponse':
          return DirectMessageOpenResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageReply':
          if (value is DirectMessageReply) {
            return value as ReturnType;
          }
          final raw = '$value';
          return DirectMessageReply.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown DirectMessageReply value: $value'),
          ) as ReturnType;
        case 'DirectMessageSendRequest':
          return DirectMessageSendRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageSendResponse':
          return DirectMessageSendResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'DirectMessageStatus':
          if (value is DirectMessageStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return DirectMessageStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown DirectMessageStatus value: $value'),
          ) as ReturnType;
        case 'DiscoveredIntegration':
          return DiscoveredIntegration.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EffectiveModelPolicy':
          return EffectiveModelPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementLimits':
          return EntitlementLimits.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementMemberUsageSummary':
          return EntitlementMemberUsageSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementOverrideEntry':
          return EntitlementOverrideEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementUsage':
          return EntitlementUsage.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementUsageTrendPoint':
          return EntitlementUsageTrendPoint.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EntitlementUsageTrendsResponse':
          return EntitlementUsageTrendsResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Entitlements':
          return Entitlements.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Event':
          return Event.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EventStreamErrorFrame':
          return EventStreamErrorFrame.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EventStreamSubscribeFrame':
          return EventStreamSubscribeFrame.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EventStreamSubscribedFrame':
          return EventStreamSubscribedFrame.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'EventStreamUnsubscribeFrame':
          return EventStreamUnsubscribeFrame.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'FleetReport':
          return FleetReport.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'FleetServiceRow':
          return FleetServiceRow.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'GathererNote':
          return GathererNote.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'GathererSource':
          return GathererSource.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'HealthInfo':
          return HealthInfo.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'InferenceModel':
          return InferenceModel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'InferenceRoutingPlane':
          if (value is InferenceRoutingPlane) {
            return value as ReturnType;
          }
          final raw = '$value';
          return InferenceRoutingPlane.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown InferenceRoutingPlane value: $value'),
          ) as ReturnType;
        case 'InferenceTierKind':
          if (value is InferenceTierKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return InferenceTierKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown InferenceTierKind value: $value'),
          ) as ReturnType;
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
        case 'Invoice':
          return Invoice.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevCompletionBillingSource':
          if (value is JevCompletionBillingSource) {
            return value as ReturnType;
          }
          final raw = '$value';
          return JevCompletionBillingSource.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown JevCompletionBillingSource value: $value'),
          ) as ReturnType;
        case 'JevDecideRequest':
          return JevDecideRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevDecideResponse':
          return JevDecideResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevDipMetricsSummary':
          return JevDipMetricsSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevKeySource':
          if (value is JevKeySource) {
            return value as ReturnType;
          }
          final raw = '$value';
          return JevKeySource.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown JevKeySource value: $value'),
          ) as ReturnType;
        case 'JevMaxCostTier':
          if (value is JevMaxCostTier) {
            return value as ReturnType;
          }
          final raw = '$value';
          return JevMaxCostTier.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown JevMaxCostTier value: $value'),
          ) as ReturnType;
        case 'JevPlatformProfileAvailability':
          return JevPlatformProfileAvailability.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevProfileScope':
          if (value is JevProfileScope) {
            return value as ReturnType;
          }
          final raw = '$value';
          return JevProfileScope.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown JevProfileScope value: $value'),
          ) as ReturnType;
        case 'JevPromptComplexityTier':
          if (value is JevPromptComplexityTier) {
            return value as ReturnType;
          }
          final raw = '$value';
          return JevPromptComplexityTier.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown JevPromptComplexityTier value: $value'),
          ) as ReturnType;
        case 'JevPromptSignals':
          return JevPromptSignals.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevReasoningTier':
          if (value is JevReasoningTier) {
            return value as ReturnType;
          }
          final raw = '$value';
          return JevReasoningTier.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown JevReasoningTier value: $value'),
          ) as ReturnType;
        case 'JevRoutingProfile':
          return JevRoutingProfile.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevRoutingProfileListResponse':
          return JevRoutingProfileListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevRoutingRules':
          return JevRoutingRules.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'JevSelectionMode':
          if (value is JevSelectionMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return JevSelectionMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown JevSelectionMode value: $value'),
          ) as ReturnType;
        case 'KVBotNamespace':
          if (value is KVBotNamespace) {
            return value as ReturnType;
          }
          final raw = '$value';
          return KVBotNamespace.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown KVBotNamespace value: $value'),
          ) as ReturnType;
        case 'KVEntry':
          return KVEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KVEntryList':
          return KVEntryList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KVNamespace':
          if (value is KVNamespace) {
            return value as ReturnType;
          }
          final raw = '$value';
          return KVNamespace.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown KVNamespace value: $value'),
          ) as ReturnType;
        case 'KVProvenance':
          if (value is KVProvenance) {
            return value as ReturnType;
          }
          final raw = '$value';
          return KVProvenance.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown KVProvenance value: $value'),
          ) as ReturnType;
        case 'KVPutRequest':
          return KVPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KVValueType':
          if (value is KVValueType) {
            return value as ReturnType;
          }
          final raw = '$value';
          return KVValueType.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown KVValueType value: $value'),
          ) as ReturnType;
        case 'KillComputerProcessRequest':
          return KillComputerProcessRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KnowledgeEntry':
          return KnowledgeEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KnowledgeEntryList':
          return KnowledgeEntryList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KnowledgeLayer':
          if (value is KnowledgeLayer) {
            return value as ReturnType;
          }
          final raw = '$value';
          return KnowledgeLayer.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown KnowledgeLayer value: $value'),
          ) as ReturnType;
        case 'KnowledgeRevision':
          return KnowledgeRevision.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KnowledgeRevisionList':
          return KnowledgeRevisionList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KnowledgeStatus':
          if (value is KnowledgeStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return KnowledgeStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown KnowledgeStatus value: $value'),
          ) as ReturnType;
        case 'KnownConnectorDirectoryEntry':
          return KnownConnectorDirectoryEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'KnownDirectoryEntry':
          return KnownDirectoryEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'LinkedAuthMethod':
          return LinkedAuthMethod.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'LinkedAuthMethodList':
          return LinkedAuthMethodList.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'ListComputerProcesses200Response':
          return ListComputerProcesses200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'ListInvoices200Response':
          return ListInvoices200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListKnownDirectory200Response':
          return ListKnownDirectory200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMFASitePolicies200Response':
          return ListMFASitePolicies200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMcpServers200Response':
          return ListMcpServers200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMcpTools200Response':
          return ListMcpTools200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMembers200Response':
          return ListMembers200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMemoryFiles200Response':
          return ListMemoryFiles200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListMemoryJournal200Response':
          return ListMemoryJournal200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListPlans200Response':
          return ListPlans200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListPolicyRules200Response':
          return ListPolicyRules200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListPriceList200Response':
          return ListPriceList200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListRoutines200Response':
          return ListRoutines200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ListShowcaseTemplates200Response':
          return ListShowcaseTemplates200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'LoginRequest':
          return LoginRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'LogoutRequest':
          return LogoutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MFASitePolicy':
          return MFASitePolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MFASitePolicyInput':
          return MFASitePolicyInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpGateway':
          return McpGateway.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpGatewayError':
          return McpGatewayError.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'McpGatewayRequest':
          return McpGatewayRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'MemberTeamMcpServer':
          return MemberTeamMcpServer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MemberTeamMcpServerList':
          return MemberTeamMcpServerList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MemoryFile':
          return MemoryFile.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MemoryJournalEntry':
          return MemoryJournalEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ModelComplexity':
          if (value is ModelComplexity) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelComplexity.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelComplexity value: $value'),
          ) as ReturnType;
        case 'ModelCostTier':
          if (value is ModelCostTier) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelCostTier.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelCostTier value: $value'),
          ) as ReturnType;
        case 'ModelDecisionSource':
          if (value is ModelDecisionSource) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelDecisionSource.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelDecisionSource value: $value'),
          ) as ReturnType;
        case 'ModelLockMode':
          if (value is ModelLockMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelLockMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelLockMode value: $value'),
          ) as ReturnType;
        case 'ModelProfile':
          return ModelProfile.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ModelProfileList':
          return ModelProfileList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ModelProfileScope':
          if (value is ModelProfileScope) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelProfileScope.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelProfileScope value: $value'),
          ) as ReturnType;
        case 'ModelProviderScope':
          if (value is ModelProviderScope) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelProviderScope.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelProviderScope value: $value'),
          ) as ReturnType;
        case 'ModelReasoningEffort':
          if (value is ModelReasoningEffort) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelReasoningEffort.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelReasoningEffort value: $value'),
          ) as ReturnType;
        case 'ModelRoutingMode':
          if (value is ModelRoutingMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ModelRoutingMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ModelRoutingMode value: $value'),
          ) as ReturnType;
        case 'ModelSelection':
          return ModelSelection.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MyJevRoutingConfig':
          return MyJevRoutingConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'MyPermissions':
          return MyPermissions.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'NotificationDelivery':
          return NotificationDelivery.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'NotificationDeliveryStatus':
          if (value is NotificationDeliveryStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return NotificationDeliveryStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown NotificationDeliveryStatus value: $value'),
          ) as ReturnType;
        case 'NotificationEndpoint':
          return NotificationEndpoint.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'NotificationEndpointKind':
          if (value is NotificationEndpointKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return NotificationEndpointKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown NotificationEndpointKind value: $value'),
          ) as ReturnType;
        case 'NotificationEndpointList':
          return NotificationEndpointList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'NotificationMessage':
          return NotificationMessage.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'NotificationMessageList':
          return NotificationMessageList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'NotificationPreferences':
          return NotificationPreferences.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'NotificationPriority':
          if (value is NotificationPriority) {
            return value as ReturnType;
          }
          final raw = '$value';
          return NotificationPriority.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown NotificationPriority value: $value'),
          ) as ReturnType;
        case 'NotificationScope':
          if (value is NotificationScope) {
            return value as ReturnType;
          }
          final raw = '$value';
          return NotificationScope.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown NotificationScope value: $value'),
          ) as ReturnType;
        case 'OidcProvider':
          return OidcProvider.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'OidcProviderActivationResult':
          return OidcProviderActivationResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'OidcProviderCreateRequest':
          return OidcProviderCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'OidcProviderList':
          return OidcProviderList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'OidcProviderPreset':
          if (value is OidcProviderPreset) {
            return value as ReturnType;
          }
          final raw = '$value';
          return OidcProviderPreset.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown OidcProviderPreset value: $value'),
          ) as ReturnType;
        case 'OidcProviderTestResult':
          return OidcProviderTestResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'OidcProviderUpdateRequest':
          return OidcProviderUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'OpenTunnel426Response':
          return OpenTunnel426Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PasswordLoginRequest':
          return PasswordLoginRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PasswordUpdated':
          return PasswordUpdated.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PeerDelivery':
          if (value is PeerDelivery) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PeerDelivery.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PeerDelivery value: $value'),
          ) as ReturnType;
        case 'PeerGrant':
          return PeerGrant.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PeerGrantStatus':
          if (value is PeerGrantStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PeerGrantStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PeerGrantStatus value: $value'),
          ) as ReturnType;
        case 'PeerInboundMode':
          if (value is PeerInboundMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PeerInboundMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PeerInboundMode value: $value'),
          ) as ReturnType;
        case 'PeerRequest':
          return PeerRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PeerRequestChannel':
          if (value is PeerRequestChannel) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PeerRequestChannel.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PeerRequestChannel value: $value'),
          ) as ReturnType;
        case 'PeerRequestDecision':
          if (value is PeerRequestDecision) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PeerRequestDecision.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PeerRequestDecision value: $value'),
          ) as ReturnType;
        case 'PeerRequestDecisionRequest':
          return PeerRequestDecisionRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PeerRequestList':
          return PeerRequestList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PeerRequestStatus':
          if (value is PeerRequestStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PeerRequestStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PeerRequestStatus value: $value'),
          ) as ReturnType;
        case 'PerMemberLimits':
          return PerMemberLimits.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PerUserBudgetConfig':
          return PerUserBudgetConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PerUserBudgetMemberStatus':
          return PerUserBudgetMemberStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PerUserBudgetResponse':
          return PerUserBudgetResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PermissionPair':
          return PermissionPair.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PinStorageObjectRequest':
          return PinStorageObjectRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PipelineConfig':
          return PipelineConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PipelineOutcome':
          if (value is PipelineOutcome) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PipelineOutcome.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PipelineOutcome value: $value'),
          ) as ReturnType;
        case 'PipelinePromptRelease':
          return PipelinePromptRelease.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PipelinePromptReleaseListResponse':
          return PipelinePromptReleaseListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PipelinePromptStage':
          return PipelinePromptStage.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PipelineStageTrace':
          return PipelineStageTrace.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Plan':
          return Plan.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformAdminListResponse':
          return PlatformAdminListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformAdminRecord':
          return PlatformAdminRecord.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformAuditEvent':
          return PlatformAuditEvent.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformAuditEventExport':
          return PlatformAuditEventExport.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformAuditEventList':
          return PlatformAuditEventList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostCircuitBreaker':
          return PlatformBifrostCircuitBreaker.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostConfig':
          return PlatformBifrostConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostModel':
          return PlatformBifrostModel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostModelList':
          return PlatformBifrostModelList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostOverview':
          return PlatformBifrostOverview.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostProvider':
          return PlatformBifrostProvider.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostProviderListResponse':
          return PlatformBifrostProviderListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostRoutingPolicy':
          return PlatformBifrostRoutingPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformBifrostStatus':
          return PlatformBifrostStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformConfigValidationResult':
          return PlatformConfigValidationResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformInferenceMeteringSummary':
          return PlatformInferenceMeteringSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformJevOverview':
          return PlatformJevOverview.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformJevSettings':
          return PlatformJevSettings.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformMaintenanceState':
          return PlatformMaintenanceState.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOnboardingSettings':
          return PlatformOnboardingSettings.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOnboardingSettingsUpdateRequest':
          return PlatformOnboardingSettingsUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOrg':
          return PlatformOrg.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOrgCreateRequest':
          return PlatformOrgCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOrgList':
          return PlatformOrgList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOrgUpdateRequest':
          return PlatformOrgUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOtelConfig':
          return PlatformOtelConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOtelRevisionSummary':
          return PlatformOtelRevisionSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOtelStatus':
          return PlatformOtelStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformOtelValidationError':
          return PlatformOtelValidationError.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformPlan':
          return PlatformPlan.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformPlanBillingInterval':
          if (value is PlatformPlanBillingInterval) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PlatformPlanBillingInterval.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PlatformPlanBillingInterval value: $value'),
          ) as ReturnType;
        case 'PlatformPlanKind':
          if (value is PlatformPlanKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PlatformPlanKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PlatformPlanKind value: $value'),
          ) as ReturnType;
        case 'PlatformPlanListResponse':
          return PlatformPlanListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformPlanQuotas':
          return PlatformPlanQuotas.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformPlanStatus':
          if (value is PlatformPlanStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PlatformPlanStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PlatformPlanStatus value: $value'),
          ) as ReturnType;
        case 'PlatformSecretExternalStatus':
          return PlatformSecretExternalStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformSecretListResponse':
          return PlatformSecretListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformSecretMetadata':
          return PlatformSecretMetadata.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformTokenPolicy':
          return PlatformTokenPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformTokenPolicyList':
          return PlatformTokenPolicyList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformTokenPolicyPutRequest':
          return PlatformTokenPolicyPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUser':
          return PlatformUser.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserCreateRequest':
          return PlatformUserCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserInvite':
          return PlatformUserInvite.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserInviteCreateRequest':
          return PlatformUserInviteCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserInviteList':
          return PlatformUserInviteList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserInviteUpdateRequest':
          return PlatformUserInviteUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserList':
          return PlatformUserList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserMembershipAssignRequest':
          return PlatformUserMembershipAssignRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PlatformUserUpdateRequest':
          return PlatformUserUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'PromoteKnowledgeEntryRequest':
          return PromoteKnowledgeEntryRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptBlock':
          return PromptBlock.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptEffectiveSlot':
          return PromptEffectiveSlot.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptHints':
          return PromptHints.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptLayer':
          return PromptLayer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptMergeMode':
          if (value is PromptMergeMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptMergeMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptMergeMode value: $value'),
          ) as ReturnType;
        case 'PromptModelRole':
          if (value is PromptModelRole) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptModelRole.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptModelRole value: $value'),
          ) as ReturnType;
        case 'PromptOverride':
          return PromptOverride.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptOverrideCreateRequest':
          return PromptOverrideCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptOverrideList':
          return PromptOverrideList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptOverrideRevertRequest':
          return PromptOverrideRevertRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptOverrideRevision':
          return PromptOverrideRevision.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptOverrideRevisionList':
          return PromptOverrideRevisionList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptOverrideStatus':
          if (value is PromptOverrideStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptOverrideStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptOverrideStatus value: $value'),
          ) as ReturnType;
        case 'PromptOverrideUpdateRequest':
          return PromptOverrideUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptPlacement':
          if (value is PromptPlacement) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptPlacement.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptPlacement value: $value'),
          ) as ReturnType;
        case 'PromptPreviewRequest':
          return PromptPreviewRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptPreviewResponse':
          return PromptPreviewResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptScenario':
          if (value is PromptScenario) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptScenario.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptScenario value: $value'),
          ) as ReturnType;
        case 'PromptScopeKind':
          if (value is PromptScopeKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptScopeKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptScopeKind value: $value'),
          ) as ReturnType;
        case 'PromptSideCallTrace':
          return PromptSideCallTrace.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptSlot':
          return PromptSlot.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptSlotGroup':
          if (value is PromptSlotGroup) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptSlotGroup.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptSlotGroup value: $value'),
          ) as ReturnType;
        case 'PromptSlotList':
          return PromptSlotList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptSlotVar':
          return PromptSlotVar.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PromptStage':
          if (value is PromptStage) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptStage.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptStage value: $value'),
          ) as ReturnType;
        case 'PromptVarTrust':
          if (value is PromptVarTrust) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PromptVarTrust.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PromptVarTrust value: $value'),
          ) as ReturnType;
        case 'PublicAuthProvider':
          return PublicAuthProvider.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicAuthProviderList':
          return PublicAuthProviderList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicChangelogEntry':
          return PublicChangelogEntry.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicClientChannel':
          if (value is PublicClientChannel) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PublicClientChannel.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PublicClientChannel value: $value'),
          ) as ReturnType;
        case 'PublicClientDownload':
          return PublicClientDownload.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicClientRelease':
          return PublicClientRelease.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicClientsCatalog':
          return PublicClientsCatalog.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicCloudOverallStatus':
          if (value is PublicCloudOverallStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PublicCloudOverallStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PublicCloudOverallStatus value: $value'),
          ) as ReturnType;
        case 'PublicCloudStatus':
          return PublicCloudStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicConnectedAgentsSummary':
          return PublicConnectedAgentsSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicCorpusInfo':
          return PublicCorpusInfo.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicPlatformLinks':
          return PublicPlatformLinks.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicPlatformStatus':
          return PublicPlatformStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicProbedSummary':
          return PublicProbedSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublicServiceHealthStatus':
          if (value is PublicServiceHealthStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PublicServiceHealthStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PublicServiceHealthStatus value: $value'),
          ) as ReturnType;
        case 'PublicServiceParity':
          if (value is PublicServiceParity) {
            return value as ReturnType;
          }
          final raw = '$value';
          return PublicServiceParity.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown PublicServiceParity value: $value'),
          ) as ReturnType;
        case 'PublicServiceStatus':
          return PublicServiceStatus.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublishPipelinePromptRequest':
          return PublishPipelinePromptRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PublisherKeyInfo':
          return PublisherKeyInfo.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PushToken':
          return PushToken.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutAccountModelPolicyRequest':
          return PutAccountModelPolicyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutBillingBudgetRequest':
          return PutBillingBudgetRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutBrowserRoutingRequest':
          return PutBrowserRoutingRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutClientVersionPolicyRequest':
          return PutClientVersionPolicyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutCredentialGrantsRequest':
          return PutCredentialGrantsRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutEntitlementOverridesRequest':
          return PutEntitlementOverridesRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutIntegrationDomainPolicyRequest':
          return PutIntegrationDomainPolicyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutKnowledgeEntryRequest':
          return PutKnowledgeEntryRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutKnownDirectoryEntryRequest':
          return PutKnownDirectoryEntryRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutPerUserBudgetRequest':
          return PutPerUserBudgetRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutPlanRequest':
          return PutPlanRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutPlatformBifrostModelsRequest':
          return PutPlatformBifrostModelsRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutPlatformBifrostProviderSecretRequest':
          return PutPlatformBifrostProviderSecretRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutPlatformJevSettingsRequest':
          return PutPlatformJevSettingsRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutPlatformMaintenanceRequest':
          return PutPlatformMaintenanceRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutPriceListEntryRequest':
          return PutPriceListEntryRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutRoutineAttachmentsRequest':
          return PutRoutineAttachmentsRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutStoragePolicyRequest':
          return PutStoragePolicyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutTeamInferenceConfigRequest':
          return PutTeamInferenceConfigRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutTeamJevPolicyRequest':
          return PutTeamJevPolicyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'PutTeamPermissionsRequest':
          return PutTeamPermissionsRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthDecision':
          if (value is ReauthDecision) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ReauthDecision.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ReauthDecision value: $value'),
          ) as ReturnType;
        case 'ReauthRequest':
          return ReauthRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthRequestApproveRequest':
          return ReauthRequestApproveRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthRequestApproveResponse':
          return ReauthRequestApproveResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthRequestCreateRequest':
          return ReauthRequestCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthRequestCreateResponse':
          return ReauthRequestCreateResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthRequestList':
          return ReauthRequestList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthRequestPollRequest':
          return ReauthRequestPollRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthRequestPollResponse':
          return ReauthRequestPollResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReauthStatus':
          if (value is ReauthStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ReauthStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ReauthStatus value: $value'),
          ) as ReturnType;
        case 'RefreshSessionRequest':
          return RefreshSessionRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RegisterPushTokenRequest':
          return RegisterPushTokenRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RegistryListing':
          if (value is RegistryListing) {
            return value as ReturnType;
          }
          final raw = '$value';
          return RegistryListing.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown RegistryListing value: $value'),
          ) as ReturnType;
        case 'RegistryPlugin':
          return RegistryPlugin.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RegistryVersionSummary':
          return RegistryVersionSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RejectKnowledgeProposalRequest':
          return RejectKnowledgeProposalRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ReplySentinel':
          if (value is ReplySentinel) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ReplySentinel.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ReplySentinel value: $value'),
          ) as ReturnType;
        case 'ResearchArtifactFormat':
          if (value is ResearchArtifactFormat) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ResearchArtifactFormat.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ResearchArtifactFormat value: $value'),
          ) as ReturnType;
        case 'ResearchBundle':
          return ResearchBundle.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ResearchBundleDetail':
          return ResearchBundleDetail.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ResearchBundleList':
          return ResearchBundleList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ResearchContradiction':
          return ResearchContradiction.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ResearchNoteConfidence':
          if (value is ResearchNoteConfidence) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ResearchNoteConfidence.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ResearchNoteConfidence value: $value'),
          ) as ReturnType;
        case 'ResearchSourceKind':
          if (value is ResearchSourceKind) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ResearchSourceKind.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ResearchSourceKind value: $value'),
          ) as ReturnType;
        case 'ResearchStatus':
          if (value is ResearchStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ResearchStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ResearchStatus value: $value'),
          ) as ReturnType;
        case 'RestartComputerBrowserRequest':
          return RestartComputerBrowserRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RestorePipelinePromptRequest':
          return RestorePipelinePromptRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RevokePlatformSecretRequest':
          return RevokePlatformSecretRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RotateByokKeyRequest':
          return RotateByokKeyRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RotateCredentialRequest':
          return RotateCredentialRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RotatePlatformSecretRequest':
          return RotatePlatformSecretRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Routine':
          return Routine.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RoutineRunOutput':
          return RoutineRunOutput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RoutineRunStepsPage':
          return RoutineRunStepsPage.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RoutineStep':
          return RoutineStep.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RoutineStepRun':
          return RoutineStepRun.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RoutineTrigger':
          return RoutineTrigger.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Run':
          return Run.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunMessageBlock':
          return RunMessageBlock.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunPromptPack':
          return RunPromptPack.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunTaskNamePutRequest':
          return RunTaskNamePutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunTransfer':
          return RunTransfer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunTransferBatch':
          return RunTransferBatch.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunTransferList':
          return RunTransferList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunTransferMode':
          if (value is RunTransferMode) {
            return value as ReturnType;
          }
          final raw = '$value';
          return RunTransferMode.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown RunTransferMode value: $value'),
          ) as ReturnType;
        case 'RunTransferPlacement':
          if (value is RunTransferPlacement) {
            return value as ReturnType;
          }
          final raw = '$value';
          return RunTransferPlacement.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown RunTransferPlacement value: $value'),
          ) as ReturnType;
        case 'RunTransferStatus':
          if (value is RunTransferStatus) {
            return value as ReturnType;
          }
          final raw = '$value';
          return RunTransferStatus.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown RunTransferStatus value: $value'),
          ) as ReturnType;
        case 'RunUsageBucket':
          return RunUsageBucket.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunUsageItem':
          return RunUsageItem.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'RunUsageReceipt':
          return RunUsageReceipt.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimEmail':
          return ScimEmail.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimError':
          return ScimError.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimGroup':
          return ScimGroup.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimGroupCreateRequest':
          return ScimGroupCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimGroupListResponse':
          return ScimGroupListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimGroupMember':
          return ScimGroupMember.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimMeta':
          return ScimMeta.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimName':
          return ScimName.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimPatchOp':
          return ScimPatchOp.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimPatchOperation':
          return ScimPatchOperation.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimUser':
          return ScimUser.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimUserCreateRequest':
          return ScimUserCreateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ScimUserListResponse':
          return ScimUserListResponse.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SearchRegistry200Response':
          return SearchRegistry200Response.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SelectDecision':
          return SelectDecision.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SelectInferenceModelRequest':
          return SelectInferenceModelRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SelectRunModelRequest':
          return SelectRunModelRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SelectableModelCatalog':
          return SelectableModelCatalog.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SelectionCandidate':
          return SelectionCandidate.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SendNotificationRequest':
          return SendNotificationRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Session':
          return Session.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SettingsMenuItemCapability':
          return SettingsMenuItemCapability.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseBot':
          return ShowcaseBot.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseChannel':
          return ShowcaseChannel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseGrant':
          return ShowcaseGrant.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseOutputs':
          return ShowcaseOutputs.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcasePlan':
          return ShowcasePlan.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcasePlanRequest':
          return ShowcasePlanRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcasePlanStep':
          return ShowcasePlanStep.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcasePolicyRule':
          return ShowcasePolicyRule.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcasePrerequisite':
          return ShowcasePrerequisite.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseRealm':
          if (value is ShowcaseRealm) {
            return value as ReturnType;
          }
          final raw = '$value';
          return ShowcaseRealm.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown ShowcaseRealm value: $value'),
          ) as ReturnType;
        case 'ShowcaseRoutine':
          return ShowcaseRoutine.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseSkillRef':
          return ShowcaseSkillRef.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseStep':
          return ShowcaseStep.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseStepAuthz':
          return ShowcaseStepAuthz.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseTemplate':
          return ShowcaseTemplate.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseTemplateSummary':
          return ShowcaseTemplateSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseToolBinding':
          return ShowcaseToolBinding.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseTrigger':
          return ShowcaseTrigger.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseVariable':
          return ShowcaseVariable.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'ShowcaseWebsiteCopy':
          return ShowcaseWebsiteCopy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignInCancelInput':
          return SignInCancelInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignInFinishInput':
          return SignInFinishInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignInMFACodeInput':
          return SignInMFACodeInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignInMFACodeResult':
          return SignInMFACodeResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignInRequest':
          return SignInRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignInTakeOverInput':
          return SignInTakeOverInput.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'SignupRequest':
          return SignupRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'StorageCategory':
          if (value is StorageCategory) {
            return value as ReturnType;
          }
          final raw = '$value';
          return StorageCategory.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown StorageCategory value: $value'),
          ) as ReturnType;
        case 'StorageCategoryUsage':
          return StorageCategoryUsage.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'StorageObject':
          return StorageObject.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'StorageObjectList':
          return StorageObjectList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'StoragePolicy':
          return StoragePolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'StorageSummary':
          return StorageSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'StorageTier':
          if (value is StorageTier) {
            return value as ReturnType;
          }
          final raw = '$value';
          return StorageTier.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown StorageTier value: $value'),
          ) as ReturnType;
        case 'TeachDraft':
          return TeachDraft.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeachSession':
          return TeachSession.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamByokKey':
          return TeamByokKey.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamByokKeyList':
          return TeamByokKeyList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamInferenceCatalogModel':
          return TeamInferenceCatalogModel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamInferenceConfig':
          return TeamInferenceConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamJevConfig':
          return TeamJevConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamMcpServer':
          return TeamMcpServer.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamMcpServerList':
          return TeamMcpServerList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamPermissionDeleteResult':
          return TeamPermissionDeleteResult.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamPermissionsConfig':
          return TeamPermissionsConfig.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamPromptsPolicySummary':
          return TeamPromptsPolicySummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamSharedIntegration':
          return TeamSharedIntegration.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamSharedPlugin':
          return TeamSharedPlugin.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamSharedSkill':
          return TeamSharedSkill.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TeamStoragePolicySummary':
          return TeamStoragePolicySummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TestModelProfileRequest':
          return TestModelProfileRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TieredSelectableModel':
          return TieredSelectableModel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TokenClass':
          if (value is TokenClass) {
            return value as ReturnType;
          }
          final raw = '$value';
          return TokenClass.values.firstWhere(
            (e) => e.value == raw || e.name == raw,
            orElse: () => throw FormatException('Unknown TokenClass value: $value'),
          ) as ReturnType;
        case 'TokenPolicy':
          return TokenPolicy.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TokenPolicyList':
          return TokenPolicyList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TokenPolicyPutRequest':
          return TokenPolicyPutRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'TransferBotTasksRequest':
          return TransferBotTasksRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'Tunnel':
          return Tunnel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UndoKnowledgeEntryRequest':
          return UndoKnowledgeEntryRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateBrowserBackendRequest':
          return UpdateBrowserBackendRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateCredentialRequest':
          return UpdateCredentialRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateJevRoutingProfileRequest':
          return UpdateJevRoutingProfileRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateModelProfileRequest':
          return UpdateModelProfileRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateOrgLimitsRequest':
          return UpdateOrgLimitsRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdatePlatformAdminRequest':
          return UpdatePlatformAdminRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdatePlatformPlanRequest':
          return UpdatePlatformPlanRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateTeamMcpServerRequest':
          return UpdateTeamMcpServerRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpdateUserByokModelRequest':
          return UpdateUserByokModelRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpsertTeamSharedIntegrationRequest':
          return UpsertTeamSharedIntegrationRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpsertTeamSharedPluginRequest':
          return UpsertTeamSharedPluginRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UpsertTeamSharedSkillRequest':
          return UpsertTeamSharedSkillRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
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
        case 'UserByokKey':
          return UserByokKey.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserByokKeyList':
          return UserByokKeyList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserByokModel':
          return UserByokModel.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserByokModelList':
          return UserByokModelList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserMembershipSummary':
          return UserMembershipSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserProfile':
          return UserProfile.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserProfileUpdateRequest':
          return UserProfileUpdateRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserTokenList':
          return UserTokenList.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'UserTokenSummary':
          return UserTokenSummary.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'WebhookEndpoint':
          return WebhookEndpoint.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'WorkspaceCapabilities':
          return WorkspaceCapabilities.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'WorkspaceSettingsMenuCapabilities':
          return WorkspaceSettingsMenuCapabilities.fromJson(value as Map<String, dynamic>) as ReturnType;
        case 'WriteComputerFileRequest':
          return WriteComputerFileRequest.fromJson(value as Map<String, dynamic>) as ReturnType;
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