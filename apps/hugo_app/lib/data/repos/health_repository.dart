import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';

import '../api_provider.dart';
import 'repo_result.dart';

/// Repository wrapping generated [HealthApi] (`GET /api/v1/healthz`) for
/// version parity checks and the `/health` screen (`UIF-FL-SHELL`, `FL-HEALTH`).
class HealthRepository {
  HealthRepository({required HugoApi api}) : _healthApi = api.getHealthApi();

  final HealthApi _healthApi;

  Future<FleetReport> getFleetHealth({bool? all}) async {
    try {
      final resp = await _healthApi.getFleetHealth(all: all);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final healthRepositoryProvider = Provider<HealthRepository>(
  (ref) => HealthRepository(api: ref.watch(hugoApiProvider)),
);

final fleetHealthProvider = FutureProvider.family<FleetReport, bool>(
  (ref, all) => ref.watch(healthRepositoryProvider).getFleetHealth(all: all),
);
