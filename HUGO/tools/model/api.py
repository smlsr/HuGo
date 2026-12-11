"""API model: every HTTP operation of every HUGO process. One line per operation.
Columns: METHOD PATH operationId tag obj act   (obj '-' = public, reason in PUBLIC)
Generates: spec/openapi/*.yaml, the Casbin matrix + policy.csv, API tickets, contract-test catalog."""

# tag -> (owner ticket or None => generated API-<TAG>, resource schema, blockers for generated ticket, hours)
TAGS = {
 "auth":        ("AUTH-START-CB", "Session", [], 0),
 "oidc":        ("AUTH-PROVIDER-API", "OidcProvider", [], 0),
 "scim":        ("AUTH-SCIM-USERS", "ScimResource", [], 0),
 "me":          ("AUTH-ENFORCER", "Me", [], 0),
 "accounts":    (None, "Account", ["DB-CORE", "AUTH-ENFORCER"], 10),
 "apikeys":     ("AUTH-APIKEYS", "ApiKey", [], 0),
 "devices":     ("AUTH-DEVICE-CRED", "Device", [], 0),
 "bots":        (None, "Bot", ["DB-BOTS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 14),
 "conversations": (None, "Conversation", ["DB-BOTS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 12),
 "runs":        (None, "Run", ["DB-BOTS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 8),
 "approvals":   (None, "Approval", ["DB-APPROVALS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 10),
 "events":      ("API-EVENTS", "Event", [], 0),
 "channels":    (None, "Channel", ["DB-BOTS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 10),
 "routines":    (None, "Routine", ["DB-ROUTINES", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 12),
 "skills":      (None, "Skill", ["DB-MCP-SKILLS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 12),
 "teach":       (None, "TeachSession", ["DB-MCP-SKILLS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 8),
 "computers":   (None, "Computer", ["DB-COMPUTERS", "CON-PORTS-COMPUTER", "API-ENTITLEMENTS", "AUTH-ENFORCER"], 14),
 "computerctl": ("API-COMPUTER-CTRL", "ComputerControl", [], 0),
 "signin":      (None, "SignInRequest", ["DB-COMPUTERS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 8),
 "mcp":         (None, "McpServer", ["DB-MCP-SKILLS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 14),
 "mcpgateway":  ("MCP-GATEWAY", "McpGateway", [], 0),
 "plugins":     (None, "PluginInstall", ["DB-MCP-SKILLS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 10),
 "registry":    ("PLG-REGISTRY-API", "RegistryPlugin", [], 0),
 "memory":      (None, "MemoryFile", ["DB-BOTS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 10),
 "blobs":       ("SYNC-BLOBS", "Blob", [], 0),
 "inference":   ("INFER-PROXY", "InferenceModel", [], 0),
 "billing":     ("INFER-CREDITS", "Balance", [], 0),
 "entitlements": ("API-ENTITLEMENTS", "Entitlements", [], 0),
 "audit":       (None, "AuditEvent", ["DB-APPROVALS", "AUTH-ENFORCER"], 8),
 "policies":    (None, "PolicyRule", ["DB-APPROVALS", "CON-PORTS-CORE>pkg/ports/remote.go", "AUTH-ENFORCER"], 10),
 "hooks":       ("RTN-WEBHOOK", "WebhookEndpoint", [], 0),
 "push":        (None, "PushToken", ["DB-CORE", "CON-PORTS-MISC", "AUTH-ENFORCER"], 6),
 "health":      ("INF-FLEET", "FleetReport", [], 0),
 "platform":    (None, "Plan", ["DB-COMPUTERS", "AUTH-ENFORCER"], 8),
 "tunnel":      ("TUN-HUB", "Tunnel", [], 0),
}

OPS = """
GET  /auth/sso/start ssoStart auth - -
GET  /auth/sso/callback ssoCallback auth - -
POST /auth/login login auth - -
POST /auth/choose-account chooseAccount auth - -
POST /auth/refresh refreshSession auth - -
POST /auth/logout logout auth self write
GET  /me getMe me self read
GET  /me/permissions getMyPermissions me self read
GET  /oidc-providers listOidcProviders oidc oidc_provider admin
POST /oidc-providers createOidcProvider oidc oidc_provider admin
PATCH /oidc-providers/{providerId} updateOidcProvider oidc oidc_provider admin
POST /oidc-providers/{providerId}:test testOidcProvider oidc oidc_provider admin
GET  /accounts/{accountId} getAccount accounts account read
PATCH /accounts/{accountId} updateAccount accounts account admin
GET  /accounts/{accountId}/members listMembers accounts member read
POST /accounts/{accountId}/members inviteMember accounts member admin
PATCH /accounts/{accountId}/members/{userId} updateMemberRole accounts member admin
DELETE /accounts/{accountId}/members/{userId} removeMember accounts member admin
GET  /api-keys listApiKeys apikeys api_key admin
POST /api-keys createApiKey apikeys api_key admin
DELETE /api-keys/{keyId} revokeApiKey apikeys api_key admin
GET  /devices listDevices devices device read
POST /devices/link/start startDeviceLink devices - -
POST /devices/link/poll pollDeviceLink devices - -
POST /devices/link/approve approveDeviceLink devices device write
GET  /devices/{deviceId} getDevice devices device read
POST /devices/{deviceId}/revoke revokeDevice devices device admin
GET  /bots listBots bots bot read
POST /bots createBot bots bot write
POST /bots/import importBot bots bot write
GET  /bots/{botId} getBot bots bot read
PATCH /bots/{botId} updateBot bots bot write
DELETE /bots/{botId} deleteBot bots bot admin
PUT  /bots/{botId}/instructions putBotInstructions bots bot write
GET  /bots/{botId}/grants getBotGrants bots bot read
PUT  /bots/{botId}/grants putBotGrants bots bot write
PUT  /bots/{botId}/placement setBotPlacement bots bot write
POST /bots/{botId}/export exportBot bots bot read
GET  /bots/{botId}/conversations listConversations conversations conversation read
POST /bots/{botId}/conversations createConversation conversations conversation write
GET  /conversations/{conversationId} getConversation conversations conversation read
GET  /conversations/{conversationId}/messages listMessages conversations conversation read
POST /conversations/{conversationId}/messages sendMessage conversations conversation write
GET  /runs/{runId} getRun runs run read
POST /runs/{runId}/cancel cancelRun runs run write
GET  /runs/{runId}/events streamRunEvents runs run read
GET  /approvals listApprovals approvals approval read
GET  /approvals/{approvalId} getApproval approvals approval read
POST /approvals/{approvalId}/answer answerApproval approvals approval answer
GET  /events openEventStream events event read
GET  /channels listChannels channels channel read
POST /channels createChannel channels channel write
GET  /channels/{channelId} getChannel channels channel read
PATCH /channels/{channelId} updateChannel channels channel write
PUT  /channels/{channelId}/members putChannelMembers channels channel write
POST /channels/{channelId}/messages sendChannelMessage channels channel write
GET  /bots/{botId}/routines listRoutines routines routine read
POST /bots/{botId}/routines createRoutine routines routine write
GET  /routines/{routineId} getRoutine routines routine read
PATCH /routines/{routineId} updateRoutine routines routine write
DELETE /routines/{routineId} deleteRoutine routines routine write
POST /routines/{routineId}/run runRoutineNow routines routine write
GET  /routines/{routineId}/runs listRoutineRuns routines routine read
GET  /routines/{routineId}/webhook getRoutineWebhook hooks routine read
POST /routines/{routineId}/webhook:rotate rotateRoutineWebhook hooks routine write
POST /hooks/{endpointId} receiveWebhook hooks - -
POST /inbound-email receiveInboundEmail hooks - -
GET  /skills listSkills skills skill read
POST /skills createSkill skills skill write
POST /skills/import importSkill skills skill write
GET  /skills/{skillId} getSkill skills skill read
PUT  /skills/{skillId} putSkill skills skill write
DELETE /skills/{skillId} deleteSkill skills skill write
GET  /skills/{skillId}/revisions listSkillRevisions skills skill read
POST /skills/{skillId}/rollback rollbackSkill skills skill write
POST /skills/{skillId}/test testSkill skills skill write
POST /bots/{botId}/teach/sessions startTeachSession teach teach write
POST /teach/sessions/{sessionId}/stop stopTeachSession teach teach write
GET  /teach/sessions/{sessionId}/draft getTeachDraft teach teach read
POST /teach/sessions/{sessionId}/save saveTeachDraft teach teach write
GET  /computers listComputers computers computer read
POST /computers createComputer computers computer write
GET  /computers/{computerId} getComputer computers computer read
PATCH /computers/{computerId} updateComputer computers computer write
DELETE /computers/{computerId} deleteComputer computers computer admin
POST /computers/{computerId}/wake wakeComputer computers computer write
POST /computers/{computerId}/sleep sleepComputer computers computer write
POST /computers/{computerId}/restart-browser restartComputerBrowser computerctl computer control
GET  /computers/{computerId}/screen openComputerScreen computerctl computer control
GET  /computers/{computerId}/terminal openComputerTerminal computerctl computer control
GET  /computers/{computerId}/files listComputerFiles computerctl computer control
GET  /computers/{computerId}/files/content readComputerFile computerctl computer control
PUT  /computers/{computerId}/files/content writeComputerFile computerctl computer control
GET  /computers/{computerId}/processes listComputerProcesses computerctl computer control
POST /computers/{computerId}/processes/{pid}/kill killComputerProcess computerctl computer control
GET  /sign-in-requests listSignInRequests signin sign_in read
POST /sign-in-requests/{requestId}/take-over takeOverSignIn signin sign_in write
POST /sign-in-requests/{requestId}/finish finishSignIn signin sign_in write
POST /sign-in-requests/{requestId}/cancel cancelSignIn signin sign_in write
GET  /mcp/servers listMcpServers mcp mcp_server read
POST /mcp/servers createMcpServer mcp mcp_server write
POST /mcp/parse parseMcpPaste mcp mcp_server write
GET  /mcp/servers/{serverId} getMcpServer mcp mcp_server read
PATCH /mcp/servers/{serverId} updateMcpServer mcp mcp_server write
DELETE /mcp/servers/{serverId} deleteMcpServer mcp mcp_server write
POST /mcp/servers/{serverId}/test testMcpServer mcp mcp_server write
GET  /mcp/servers/{serverId}/tools listMcpTools mcp mcp_server read
PUT  /mcp/servers/{serverId}/tools/{tool}/policy putMcpToolPolicy mcp mcp_server write
POST /mcp/servers/{serverId}/oauth/start startMcpOAuth mcp mcp_server write
GET  /mcp/oauth/callback mcpOAuthCallback mcp - -
POST /mcp/gateway mcpGateway mcpgateway mcp_gateway use
GET  /plugins listInstalledPlugins plugins plugin read
POST /plugins/install installPlugin plugins plugin admin
GET  /plugins/{name} getInstalledPlugin plugins plugin read
POST /plugins/{name}/update updatePlugin plugins plugin admin
DELETE /plugins/{name} uninstallPlugin plugins plugin admin
GET  /registry/plugins searchRegistry registry registry read
GET  /registry/plugins/{name} getRegistryPlugin registry registry read
GET  /registry/plugins/{name}/versions listRegistryVersions registry registry read
POST /registry/publish publishPlugin registry registry write
GET  /registry/publishers/me getMyPublisher registry registry read
POST /registry/publishers claimPublisher registry registry admin
POST /registry/publishers/{publisherId}/keys addPublisherKey registry registry admin
POST /registry/plugins/{name}/versions/{version}/revoke revokeRegistryVersion registry registry admin
GET  /bots/{botId}/memory listMemoryFiles memory memory read
GET  /bots/{botId}/memory/file readMemoryFile memory memory read
PUT  /bots/{botId}/memory/file writeMemoryFile memory memory write
POST /bots/{botId}/memory/undo undoMemoryChange memory memory write
GET  /memory/shared getSharedMemory memory memory read
PUT  /memory/shared putSharedMemory memory memory write
POST /blobs/uploads createBlobUpload blobs blob write
GET  /blobs/{sha} getBlob blobs blob read
GET  /inference/models listInferenceModels inference inference use
POST /inference/chat/completions createChatCompletion inference inference use
POST /inference/responses createResponse inference inference use
POST /inference/embeddings createEmbedding inference inference use
GET  /billing/balance getBalance billing billing read
GET  /billing/usage listUsage billing billing read
POST /billing/checkout createCheckout billing billing admin
GET  /billing/invoices listInvoices billing billing read
POST /billing/webhook receiveBillingWebhook billing - -
GET  /entitlements getEntitlements entitlements entitlement read
PUT  /admin/accounts/{accountId}/entitlement-overrides putEntitlementOverrides entitlements platform admin
GET  /audit/events listAuditEvents audit audit read
GET  /audit/export exportAuditEvents audit audit read
GET  /policies listPolicyRules policies policy read
PUT  /policies putPolicyRules policies policy admin
POST /policies/test testPolicyRules policies policy admin
POST /push/tokens registerPushToken push self write
DELETE /push/tokens/{tokenId} deletePushToken push self write
GET  /healthz getFleetHealth health - -
GET  /admin/fleet getFleetDetail platform platform read
GET  /admin/plans listPlans platform platform read
PUT  /admin/plans/{planId} putPlan platform platform admin
GET  /tunnel openTunnel tunnel - -
GET  /scim/v2/Users scimListUsers scim scim admin
POST /scim/v2/Users scimCreateUser scim scim admin
GET  /scim/v2/Users/{id} scimGetUser scim scim admin
PATCH /scim/v2/Users/{id} scimPatchUser scim scim admin
DELETE /scim/v2/Users/{id} scimDeleteUser scim scim admin
GET  /scim/v2/Groups scimListGroups scim scim admin
POST /scim/v2/Groups scimCreateGroup scim scim admin
PATCH /scim/v2/Groups/{id} scimPatchGroup scim scim admin
DELETE /scim/v2/Groups/{id} scimDeleteGroup scim scim admin
"""

PUBLIC = {
 "ssoStart": "starts the OIDC redirect before any session exists",
 "ssoCallback": "IdP redirect target; authenticated by single-use state",
 "login": "exchanges an id_token for a session",
 "chooseAccount": "authenticated by the signed short-lived chooser ticket in the body",
 "refreshSession": "authenticated by the refresh token in the body",
 "startDeviceLink": "device has no credential yet; rate limited per IP",
 "pollDeviceLink": "authenticated by the device code and Ed25519 proof in the body",
 "receiveWebhook": "authenticated by the per-endpoint HMAC signature header",
 "receiveInboundEmail": "authenticated by the mail provider signature",
 "receiveBillingWebhook": "authenticated by the billing provider signature",
 "mcpOAuthCallback": "OAuth redirect target; authenticated by single-use state",
 "getFleetHealth": "status page must work logged out (VER-024)",
 "openTunnel": "authenticated by the Ed25519 device challenge inside the WebSocket handshake",
}

# Non-versioned root and internal endpoints of every process (internal.yaml)
INTERNAL = """
GET /healthz getHealthz every-process liveness, HealthInfo (VER section V3)
GET /readyz getReadyz every-process readiness: db, migrations, dependencies
GET /version getVersion every-process 5-part version string
GET /box openBoxSession hugo-boxd WebSocket + yamux JSON-RPC session; bearer HUGO_BOX_TOKEN
POST /fake/llm/v1/chat/completions fakeChatCompletion hugo-fakes deterministic OpenAI-compatible replies from fixtures (non-prod)
GET /fake/idp/.well-known/openid-configuration fakeIdpDiscovery hugo-fakes OIDC discovery of the fake IdP (non-prod)
GET /fake/idp/authorize fakeIdpAuthorize hugo-fakes auto-approving authorize endpoint (non-prod)
POST /fake/idp/token fakeIdpToken hugo-fakes token endpoint issuing recorded id_tokens (non-prod)
GET /fake/idp/jwks fakeIdpJwks hugo-fakes JWKS (non-prod)
POST /fake/mcp fakeMcp hugo-fakes streamable-HTTP MCP fixture server with 4 tools (non-prod)
POST /fake/providers/fly/v1/apps/{app}/machines fakeFlyCreateMachine hugo-fakes Fly Machines API double (non-prod)
POST /fake/providers/e2b/sandboxes fakeE2bCreateSandbox hugo-fakes E2B API double (non-prod)
POST /fake/sink/{name} fakeSink hugo-fakes records inbound webhooks and mail for assertions (non-prod)
"""

ROLES = ["owner", "admin", "member", "viewer", "approver"]
ACT_ROLES = {  # default role sets per action
 "read": ["owner", "admin", "member", "viewer"], "write": ["owner", "admin", "member"],
 "admin": ["owner", "admin"], "answer": ["owner", "admin", "member", "approver"],
 "control": ["owner", "admin", "member"], "use": ["owner", "admin", "member"],
}
OBJ_OVERRIDES = {  # (obj, act) -> roles
 ("self", "read"): ROLES, ("self", "write"): ROLES,
 ("approval", "read"): ROLES, ("conversation", "read"): ROLES, ("event", "read"): ROLES, ("bot", "read"): ROLES,
 ("billing", "read"): ["owner", "admin"], ("audit", "read"): ["owner", "admin"],
 ("api_key", "admin"): ["owner", "admin"], ("scim", "admin"): ["owner"],
 ("platform", "read"): ["operator"], ("platform", "admin"): ["operator"],
 ("registry", "admin"): ["owner", "admin", "operator"],
}

def ops():
    out = []
    for line in OPS.strip().splitlines():
        m, path, op, tag, obj, act = line.split()
        out.append(dict(method=m, path=path, op=op, tag=tag, obj=None if obj == "-" else obj, act=None if act == "-" else act))
    return out

def ops_of(tag):
    return [o["op"] for o in ops() if o["tag"] == tag]

def roles_for(obj, act):
    return OBJ_OVERRIDES.get((obj, act), ACT_ROLES[act])

def matrix():
    cells = {}
    for o in ops():
        if o["obj"]:
            cells[(o["obj"], o["act"])] = roles_for(o["obj"], o["act"])
    return cells
