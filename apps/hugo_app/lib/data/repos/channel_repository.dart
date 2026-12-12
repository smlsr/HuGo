import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';

import '../api_provider.dart';
import 'repo_result.dart';

/// Repository for group channels backed by generated [ChannelsApi].
class ChannelRepository {
  ChannelRepository({required HugoApi api})
      : _channelsApi = api.getChannelsApi();

  final ChannelsApi _channelsApi;

  Future<NetworkPage<List<Channel>>> listChannels({
    String? cursor,
    int? limit,
  }) async {
    try {
      final resp = await _channelsApi.listChannels(
        cursor: cursor,
        limit: limit,
      );
      return NetworkPage<List<Channel>>(
        List<Channel>.unmodifiable(resp.data?.items ?? const <Channel>[]),
        nextCursor: resp.data?.nextCursor,
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Channel> getChannel(String channelId) async {
    try {
      final resp = await _channelsApi.getChannel(channelId: channelId);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Channel> createChannel(
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _channelsApi.createChannel(
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Channel> updateChannel(
    String channelId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _channelsApi.updateChannel(
        channelId: channelId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Channel> putChannelMembers(
    String channelId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _channelsApi.putChannelMembers(
        channelId: channelId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  Future<Channel> sendChannelMessage(
    String channelId,
    Map<String, Object?> requestBody, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _channelsApi.sendChannelMessage(
        channelId: channelId,
        requestBody: requestBody,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }
}

final channelRepositoryProvider = Provider<ChannelRepository>(
  (ref) => ChannelRepository(api: ref.watch(hugoApiProvider)),
);
