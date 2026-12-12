import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';

import '../api_provider.dart';
import 'repo_result.dart';

Future<T> _guardApiCall<T>(Future<Response<T>> Function() call) async {
  try {
    final resp = await call();
    return resp.data as T;
  } on DioException catch (err) {
    throw HugoApiException.fromDio(err);
  }
}

Future<void> _guardVoidCall(Future<Response<void>> Function() call) async {
  try {
    await call();
  } on DioException catch (err) {
    throw HugoApiException.fromDio(err);
  }
}

/// Repository facade for routines backed by generated [RoutinesApi].
class RoutinesRepository {
  RoutinesRepository({required HugoApi api}) : _api = api.getRoutinesApi();

  final RoutinesApi _api;

  Future<NetworkPage<List<Routine>>> listRoutines(
    String botId, {
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listRoutines(botId: botId, cursor: cursor, limit: limit),
    );
    return NetworkPage<List<Routine>>(
      List<Routine>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<Routine> getRoutine(String routineId) =>
      _guardApiCall(() => _api.getRoutine(routineId: routineId));

  Future<Routine> createRoutine(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.createRoutine(
          botId: botId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<Routine> updateRoutine(
    String routineId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.updateRoutine(
          routineId: routineId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<void> deleteRoutine(String routineId, {String? idempotencyKey}) =>
      _guardVoidCall(
        () => _api.deleteRoutine(
          routineId: routineId,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<Routine> runRoutineNow(
    String routineId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.runRoutineNow(
          routineId: routineId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for skills backed by generated [SkillsApi].
class SkillsRepository {
  SkillsRepository({required HugoApi api}) : _api = api.getSkillsApi();

  final SkillsApi _api;

  Future<NetworkPage<List<Skill>>> listSkills({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listSkills(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<Skill>>(
      List<Skill>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<Skill> getSkill(String skillId) =>
      _guardApiCall(() => _api.getSkill(skillId: skillId));

  Future<Skill> createSkill(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.createSkill(
          skillCreateRequest: SkillCreateRequest.fromJson(
            Map<String, dynamic>.from(body),
          ),
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<Skill> putSkill(
    String skillId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.putSkill(
          skillId: skillId,
          skillPutRequest: SkillPutRequest.fromJson(
            Map<String, dynamic>.from(body),
          ),
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<void> deleteSkill(String skillId, {String? idempotencyKey}) =>
      _guardVoidCall(
        () => _api.deleteSkill(
          skillId: skillId,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for installed plugins backed by generated [PluginsApi].
class PluginsRepository {
  PluginsRepository({required HugoApi api}) : _api = api.getPluginsApi();

  final PluginsApi _api;

  Future<NetworkPage<List<PluginInstall>>> listInstalledPlugins({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listInstalledPlugins(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<PluginInstall>>(
      List<PluginInstall>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<PluginInstall> installPlugin(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.installPlugin(
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<void> uninstallPlugin(String name, {String? idempotencyKey}) =>
      _guardVoidCall(
        () => _api.uninstallPlugin(
          name: name,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for MCP servers backed by generated [McpApi].
class McpRepository {
  McpRepository({required HugoApi api}) : _api = api.getMcpApi();

  final McpApi _api;

  Future<NetworkPage<List<McpServer>>> listServers({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listMcpServers(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<McpServer>>(
      List<McpServer>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<McpServer> createServer(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.createMcpServer(
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<void> deleteServer(String serverId, {String? idempotencyKey}) =>
      _guardVoidCall(
        () => _api.deleteMcpServer(
          serverId: serverId,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for computers backed by generated [ComputersApi].
class ComputersRepository {
  ComputersRepository({required HugoApi api}) : _api = api.getComputersApi();

  final ComputersApi _api;

  Future<NetworkPage<List<Computer>>> listComputers({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listComputers(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<Computer>>(
      List<Computer>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<Computer> getComputer(String computerId) =>
      _guardApiCall(() => _api.getComputer(computerId: computerId));

  Future<Computer> wakeComputer(
    String computerId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.wakeComputer(
          computerId: computerId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<Computer> sleepComputer(
    String computerId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.sleepComputer(
          computerId: computerId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for linked devices backed by generated [DevicesApi].
class DevicesRepository {
  DevicesRepository({required HugoApi api}) : _api = api.getDevicesApi();

  final DevicesApi _api;

  Future<NetworkPage<List<Device>>> listDevices({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listDevices(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<Device>>(
      List<Device>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<Device> revokeDevice(
    String deviceId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.revokeDevice(
          deviceId: deviceId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for memory files backed by generated [MemoryApi].
class MemoryRepository {
  MemoryRepository({required HugoApi api}) : _api = api.getMemoryApi();

  final MemoryApi _api;

  Future<NetworkPage<List<MemoryFile>>> listMemoryFiles(
    String botId, {
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listMemoryFiles(botId: botId, cursor: cursor, limit: limit),
    );
    return NetworkPage<List<MemoryFile>>(
      List<MemoryFile>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<MemoryFile> readMemoryFile(String botId) =>
      _guardApiCall(() => _api.readMemoryFile(botId: botId));

  Future<MemoryFile> writeMemoryFile(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.writeMemoryFile(
          botId: botId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for audit events backed by generated [AuditApi].
class AuditRepository {
  AuditRepository({required HugoApi api}) : _api = api.getAuditApi();

  final AuditApi _api;

  Future<NetworkPage<List<AuditEvent>>> listAuditEvents({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listAuditEvents(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<AuditEvent>>(
      List<AuditEvent>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }
}

/// Repository facade for inference models backed by generated [InferenceApi].
class InferenceRepository {
  InferenceRepository({required HugoApi api}) : _api = api.getInferenceApi();

  final InferenceApi _api;

  Future<NetworkPage<List<Map<String, Object?>>>> listModels({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listInferenceModels(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<Map<String, Object?>>>(
      List<Map<String, Object?>>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }
}

/// Repository facade for blobs backed by generated [BlobsApi].
class BlobsRepository {
  BlobsRepository({required HugoApi api}) : _api = api.getBlobsApi();

  final BlobsApi _api;

  Future<Blob> createBlobUpload(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.createBlobUpload(
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<Blob> getBlob(String sha) =>
      _guardApiCall(() => _api.getBlob(sha: sha));
}

/// Repository facade for push tokens backed by generated [PushApi].
class PushRepository {
  PushRepository({required HugoApi api}) : _api = api.getPushApi();

  final PushApi _api;

  Future<PushToken> registerPushToken(
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.registerPushToken(
          registerPushTokenRequest: RegisterPushTokenRequest.fromJson(
            Map<String, dynamic>.from(body),
          ),
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<void> deletePushToken(String tokenId, {String? idempotencyKey}) =>
      _guardVoidCall(
        () => _api.deletePushToken(
          tokenId: tokenId,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for Teach mode backed by generated [TeachApi].
class TeachRepository {
  TeachRepository({required HugoApi api}) : _api = api.getTeachApi();

  final TeachApi _api;

  Future<TeachSession> startSession(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.startTeachSession(
          botId: botId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<TeachSession> stopSession(
    String sessionId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.stopTeachSession(
          sessionId: sessionId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for sign-in takeover requests backed by generated [SigninApi].
class SignInRepository {
  SignInRepository({required HugoApi api}) : _api = api.getSigninApi();

  final SigninApi _api;

  Future<NetworkPage<List<SignInRequest>>> listRequests({
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listSignInRequests(cursor: cursor, limit: limit),
    );
    return NetworkPage<List<SignInRequest>>(
      List<SignInRequest>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }

  Future<SignInRequest> takeOver(
    String requestId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.takeOverSignIn(
          requestId: requestId,
          signInTakeOverInput: SignInTakeOverInput.fromJson(
            Map<String, dynamic>.from(body),
          ),
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<SignInRequest> finish(
    String requestId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.finishSignIn(
          requestId: requestId,
          signInFinishInput: SignInFinishInput.fromJson(
            Map<String, dynamic>.from(body),
          ),
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );
}

/// Repository facade for accounts & members backed by generated [AccountsApi].
class AccountRepository {
  AccountRepository({required HugoApi api}) : _api = api.getAccountsApi();

  final AccountsApi _api;

  Future<Account> getAccount(String accountId) =>
      _guardApiCall(() => _api.getAccount(accountId: accountId));

  Future<Account> updateAccount(
    String accountId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) =>
      _guardApiCall(
        () => _api.updateAccount(
          accountId: accountId,
          requestBody: body,
          idempotencyKey: resolveIdempotencyKey(idempotencyKey),
        ),
      );

  Future<NetworkPage<List<Account>>> listMembers(
    String accountId, {
    String? cursor,
    int? limit,
  }) async {
    final data = await _guardApiCall(
      () => _api.listMembers(
        accountId: accountId,
        cursor: cursor,
        limit: limit,
      ),
    );
    return NetworkPage<List<Account>>(
      List<Account>.unmodifiable(data.items),
      nextCursor: data.nextCursor,
    );
  }
}

final routinesRepositoryProvider = Provider<RoutinesRepository>(
  (ref) => RoutinesRepository(api: ref.watch(hugoApiProvider)),
);
final skillsRepositoryProvider = Provider<SkillsRepository>(
  (ref) => SkillsRepository(api: ref.watch(hugoApiProvider)),
);
final pluginsRepositoryProvider = Provider<PluginsRepository>(
  (ref) => PluginsRepository(api: ref.watch(hugoApiProvider)),
);
final mcpRepositoryProvider = Provider<McpRepository>(
  (ref) => McpRepository(api: ref.watch(hugoApiProvider)),
);
final computersRepositoryProvider = Provider<ComputersRepository>(
  (ref) => ComputersRepository(api: ref.watch(hugoApiProvider)),
);
final devicesRepositoryProvider = Provider<DevicesRepository>(
  (ref) => DevicesRepository(api: ref.watch(hugoApiProvider)),
);
final memoryRepositoryProvider = Provider<MemoryRepository>(
  (ref) => MemoryRepository(api: ref.watch(hugoApiProvider)),
);
final auditRepositoryProvider = Provider<AuditRepository>(
  (ref) => AuditRepository(api: ref.watch(hugoApiProvider)),
);
final inferenceRepositoryProvider = Provider<InferenceRepository>(
  (ref) => InferenceRepository(api: ref.watch(hugoApiProvider)),
);
final blobsRepositoryProvider = Provider<BlobsRepository>(
  (ref) => BlobsRepository(api: ref.watch(hugoApiProvider)),
);
final pushRepositoryProvider = Provider<PushRepository>(
  (ref) => PushRepository(api: ref.watch(hugoApiProvider)),
);
final teachRepositoryProvider = Provider<TeachRepository>(
  (ref) => TeachRepository(api: ref.watch(hugoApiProvider)),
);
final signInRepositoryProvider = Provider<SignInRepository>(
  (ref) => SignInRepository(api: ref.watch(hugoApiProvider)),
);
final accountRepositoryProvider = Provider<AccountRepository>(
  (ref) => AccountRepository(api: ref.watch(hugoApiProvider)),
);
