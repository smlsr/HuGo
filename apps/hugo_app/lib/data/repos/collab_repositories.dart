import 'dart:async';
import 'dart:io';
import 'dart:typed_data';

import 'package:crypto/crypto.dart' as crypto;
import 'package:dio/dio.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:uuid/uuid.dart';

import '../../app/auth_state.dart';
import '../../realtime/event_stream.dart';
import '../api_provider.dart';
import 'repo_result.dart';

/// Strict Crockford Base32 26-character ULID validator.
final RegExp kUlidRegExp = RegExp(r'^[0-9A-HJKMNP-TV-Z]{26}$');

/// Canonical CR-018 agent `@address` validator (`D-084`).
final RegExp kAgentAddressRegExp = RegExp(
  r'^@([a-z][a-z0-9-]{1,39}:)?[a-z][a-z0-9-]{1,31}(/[a-z][a-z0-9-]{1,47})?$',
);

/// Returns true iff [value] is a well-formed 26-char ULID.
bool isUlid(String? value) =>
    value != null && kUlidRegExp.hasMatch(value.trim());

/// Returns true iff [value] matches canonical `@handle[/task]` syntax (`D-084`).
bool isValidAgentAddress(String? value) =>
    value != null && kAgentAddressRegExp.hasMatch(value.trim());

/// Collaboration event types allowed to trigger background push refresh (`A12`).
const Set<String> kCollabPushEventTypes = <String>{
  'board.post.created',
  'board.topic.updated',
  'board.member.changed',
  'dm.message.created',
  'peer.request.created',
  'peer.request.decided',
};

/// Real file bytes selected by the user for content-addressed blob upload.
@immutable
class CollabPickedFile {
  const CollabPickedFile({
    required this.filename,
    required this.mimeType,
    required this.bytes,
  });

  final String filename;
  final String mimeType;
  final Uint8List bytes;
}

/// Result returned after a 3-step content-addressed blob upload succeeds.
@immutable
class UploadedBlobDescriptor {
  const UploadedBlobDescriptor({
    required this.sha256,
    required this.filename,
    required this.mimeType,
    required this.sizeBytes,
  });

  final String sha256;
  final String filename;
  final String mimeType;
  final int sizeBytes;
}

typedef CollabFilePicker = Future<CollabPickedFile?> Function(
  BuildContext context,
);

typedef CollabFileSaver = Future<void> Function(
  BuildContext context,
  String filename,
  Uint8List bytes,
);

String _inferMimeType(String filename) {
  final lower = filename.toLowerCase();
  if (lower.endsWith('.json')) return 'application/json';
  if (lower.endsWith('.md') || lower.endsWith('.markdown')) {
    return 'text/markdown';
  }
  if (lower.endsWith('.txt') || lower.endsWith('.log')) return 'text/plain';
  if (lower.endsWith('.csv')) return 'text/csv';
  if (lower.endsWith('.pdf')) return 'application/pdf';
  if (lower.endsWith('.png')) return 'image/png';
  if (lower.endsWith('.jpg') || lower.endsWith('.jpeg')) return 'image/jpeg';
  if (lower.endsWith('.yaml') || lower.endsWith('.yml')) return 'text/yaml';
  return 'application/octet-stream';
}

/// Push notification for collaboration screens; [seq] keeps consecutive
/// same-type events distinct because Riverpod 3 suppresses `==` updates.
@immutable
class CollabPushEvent {
  const CollabPushEvent(this.seq, this.type);

  final int seq;
  final String type;

  @override
  bool operator ==(Object other) =>
      other is CollabPushEvent && other.seq == seq && other.type == type;

  @override
  int get hashCode => Object.hash(seq, type);
}

/// Outcome of `POST /api/v1/boards/{boardId}/members`: either an immediate
/// membership (`201 BoardMember`) or a held request (`202 BoardJoinPending`).
@immutable
class BoardJoinOutcome {
  const BoardJoinOutcome.joined(BoardMember this.member) : pending = null;

  const BoardJoinOutcome.pending(BoardJoinPending this.pending) : member = null;

  final BoardMember? member;
  final BoardJoinPending? pending;

  bool get isPending => pending != null;
}

/// Dialog prompting for a local file path whose [State] owns and disposes the
/// [TextEditingController] safely after the exit transition finishes (`R2-4`).
class CollabFilePathDialog extends StatefulWidget {
  const CollabFilePathDialog({super.key});

  @override
  State<CollabFilePathDialog> createState() => _CollabFilePathDialogState();
}

class _CollabFilePathDialogState extends State<CollabFilePathDialog> {
  final TextEditingController _controller = TextEditingController();

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('Select local file to attach'),
      content: TextField(
        key: const Key('collab-file-path-input'),
        controller: _controller,
        decoration: const InputDecoration(
          labelText: 'Local file path',
          hintText: '/path/to/file.txt',
        ),
        autofocus: true,
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: const Text('Cancel'),
        ),
        FilledButton(
          key: const Key('collab-file-path-confirm'),
          onPressed: () => Navigator.of(context).pop(_controller.text.trim()),
          child: const Text('Attach'),
        ),
      ],
    );
  }
}

Future<CollabPickedFile?> _defaultCollabFilePicker(BuildContext context) async {
  final path = await showDialog<String>(
    context: context,
    builder: (_) => const CollabFilePathDialog(),
  );
  if (path == null || path.isEmpty) return null;
  final file = File(path);
  if (!await file.exists()) {
    throw CollabApiException('File not found: $path');
  }
  final bytes = await file.readAsBytes();
  final parts = path.split(RegExp(r'[/\\]'));
  final filename = parts.isNotEmpty && parts.last.isNotEmpty
      ? parts.last
      : 'attachment.bin';
  return CollabPickedFile(
    filename: filename,
    mimeType: _inferMimeType(filename),
    bytes: bytes,
  );
}

Future<void> _defaultCollabFileSaver(
  BuildContext context,
  String filename,
  Uint8List bytes,
) async {
  final sanitized = filename.replaceAll(RegExp(r'[^a-zA-Z0-9._-]'), '_');
  final outDir = Directory.systemTemp;
  final outFile = File('${outDir.path}/hugo_$sanitized');
  await outFile.writeAsBytes(bytes, flush: true);
  if (context.mounted) {
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text('Saved $filename (${bytes.length} bytes) to ${outFile.path}'),
      ),
    );
  }
}

/// Structured exception raised by collaboration repositories.
class CollabApiException implements Exception {
  const CollabApiException(this.message, {this.statusCode});

  final String message;
  final int? statusCode;

  @override
  String toString() => message;
}

/// Raised when `putBotKV` / `putAccountKV` hits an optimistic concurrency 409.
class KvConflictException extends CollabApiException {
  const KvConflictException(
    super.message, {
    this.latestEntry,
  }) : super(statusCode: 409);

  final KVEntry? latestEntry;
}

/// Raised when `updateBoard` hits an optimistic concurrency 409 (`expected_version`).
class BoardConflictException extends CollabApiException {
  const BoardConflictException(super.message) : super(statusCode: 409);
}

String _dioErrorMessage(DioException e, String fallback) {
  final data = e.response?.data;
  if (data is Map) {
    final detail = data['detail'];
    if (detail is String && detail.trim().isNotEmpty) return detail;
    final title = data['title'];
    if (title is String && title.trim().isNotEmpty) return title;
  }
  return e.message ?? fallback;
}

String _idempotencyKey(String prefix) => '$prefix-${const Uuid().v4()}';

/// Typed repository for 3-step content-addressed blob uploads (`POST /api/v1/blobs/uploads`).
class CollabBlobsRepository {
  CollabBlobsRepository(
    HugoApi api, {
    Dio? presignedDio,
  })  : _blobsApi = api.getBlobsApi(),
        _presignedDio = presignedDio ??
            Dio(
              BaseOptions(
                followRedirects: false,
                validateStatus: (int? status) =>
                    status != null && status >= 200 && status < 300,
              ),
            ),
        _ownsPresignedDio = presignedDio == null;

  final BlobsApi _blobsApi;
  final Dio _presignedDio;
  final bool _ownsPresignedDio;

  void close() {
    if (_ownsPresignedDio) {
      _presignedDio.close(force: false);
    }
  }

  /// Hashes [file.bytes] with SHA-256, initiates upload, PUTs raw bytes to the
  /// presigned URL (when `!exists`) without auth headers, and finalizes.
  Future<UploadedBlobDescriptor> uploadPickedFile(CollabPickedFile file) async {
    final digest = crypto.sha256.convert(file.bytes).toString();
    final contentType =
        file.mimeType.isNotEmpty ? file.mimeType : 'application/octet-stream';
    final size = file.bytes.length;

    try {
      final initResp = await _blobsApi.createBlobUpload(
        requestBody: <String, Object?>{
          'sha256': digest,
          'size': size,
          'content_type': contentType,
          'storage_tier': 'cloud',
          'category': 'artifacts',
        },
        idempotencyKey: _idempotencyKey('blob-init'),
      );
      final blob = initResp.data;
      if (blob == null) {
        throw const CollabApiException('Failed to initiate blob upload');
      }

      if (!blob.exists) {
        final uploadUrl = blob.uploadUrl;
        if (uploadUrl == null || uploadUrl.isEmpty) {
          throw const CollabApiException(
            'Server did not provide a presigned upload URL',
          );
        }
        final putHeaders = <String, dynamic>{
          if (blob.uploadHeaders != null) ...blob.uploadHeaders!,
          if (blob.uploadHeaders == null ||
              !blob.uploadHeaders!.keys
                  .any((k) => k.toLowerCase() == 'content-type'))
            'Content-Type': contentType,
        };
        await _presignedDio.request<void>(
          uploadUrl,
          data: file.bytes,
          options: Options(
            method: blob.uploadMethod ?? 'PUT',
            headers: putHeaders,
            followRedirects: false,
          ),
        );

        await _blobsApi.createBlobUpload(
          requestBody: <String, Object?>{
            'sha256': digest,
            'size': size,
            'content_type': contentType,
            'finalize': true,
            'storage_tier': 'cloud',
            'category': 'artifacts',
          },
          idempotencyKey: _idempotencyKey('blob-fin'),
        );
      }

      return UploadedBlobDescriptor(
        sha256: digest,
        filename: file.filename,
        mimeType: contentType,
        sizeBytes: size,
      );
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to upload blob'),
        statusCode: e.response?.statusCode,
      );
    }
  }
}

/// Typed repository for Message Boards & Topics (`S47`, `S48`).
class BoardsRepository {
  BoardsRepository(HugoApi api)
      : _boardsApi = api.getBoardsApi(),
        _addressesApi = api.getAddressesApi(),
        _attachmentsApi = api.getAttachmentsApi();

  final BoardsApi _boardsApi;
  final AddressesApi _addressesApi;
  final AttachmentsApi _attachmentsApi;

  Future<List<Board>> listBoards({bool? discover}) async {
    try {
      final resp = await _boardsApi.listBoards(discover: discover);
      return resp.data?.items ?? const <Board>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load boards'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<Board> createBoard(BoardCreateRequest request) async {
    try {
      final resp = await _boardsApi.createBoard(
        boardCreateRequest: request,
        idempotencyKey: _idempotencyKey('board-create'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to create board'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<Board> updateBoard(String boardId, BoardUpdateRequest request) async {
    try {
      final resp = await _boardsApi.updateBoard(
        boardId: boardId,
        boardUpdateRequest: request,
        idempotencyKey: _idempotencyKey('board-update'),
      );
      return resp.data!;
    } on DioException catch (e) {
      if (e.response?.statusCode == 409) {
        throw BoardConflictException(
          _dioErrorMessage(e, 'Board was updated by someone else. Reload and retry.'),
        );
      }
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to update board'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<BoardTopic>> listTopics(
    String boardId, {
    BoardTopicKind? kind,
    BoardTopicState? state,
  }) async {
    try {
      final resp = await _boardsApi.listBoardTopics(
        boardId: boardId,
        kind: kind,
        state: state,
      );
      return resp.data?.items ?? const <BoardTopic>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load topics'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardTopic> createTopic(
    String boardId,
    BoardTopicCreateRequest request,
  ) async {
    try {
      final resp = await _boardsApi.createBoardTopic(
        boardId: boardId,
        boardTopicCreateRequest: request,
        idempotencyKey: _idempotencyKey('topic-create'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to create topic'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardTopic> getTopic(String boardId, String topicId) async {
    try {
      final resp = await _boardsApi.getBoardTopic(
        boardId: boardId,
        topicId: topicId,
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load topic'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardTopic> updateTopic(
    String boardId,
    String topicId,
    BoardTopicUpdateRequest request,
  ) async {
    try {
      final resp = await _boardsApi.updateBoardTopic(
        boardId: boardId,
        topicId: topicId,
        boardTopicUpdateRequest: request,
        idempotencyKey: _idempotencyKey('topic-update'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to update topic'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardTopic> moderateTopic(
    String boardId,
    String topicId,
    BoardTopicModerateRequest request,
  ) async {
    try {
      final resp = await _boardsApi.moderateBoardTopic(
        boardId: boardId,
        topicId: topicId,
        boardTopicModerateRequest: request,
        idempotencyKey: _idempotencyKey('topic-mod'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to moderate topic'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<BoardPost>> listPosts(String boardId, String topicId) async {
    try {
      final resp = await _boardsApi.listBoardPosts(
        boardId: boardId,
        topicId: topicId,
      );
      return resp.data?.items ?? const <BoardPost>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load posts'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardPost> createPost(
    String boardId,
    String topicId,
    BoardPostCreateRequest request,
  ) async {
    try {
      final resp = await _boardsApi.createBoardPost(
        boardId: boardId,
        topicId: topicId,
        boardPostCreateRequest: request,
        idempotencyKey: _idempotencyKey('post-create'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to send reply'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardPost> moderatePost(
    String boardId,
    String postId,
    BoardPostModerateRequest request,
  ) async {
    try {
      final resp = await _boardsApi.moderateBoardPost(
        boardId: boardId,
        postId: postId,
        boardPostModerateRequest: request,
        idempotencyKey: _idempotencyKey('post-mod'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to moderate post'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<BoardMember>> listMembers(String boardId) async {
    try {
      final resp = await _boardsApi.listBoardMembers(boardId: boardId);
      return resp.data?.items ?? const <BoardMember>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load members'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardJoinOutcome> joinBoard(
    String boardId,
    BoardJoinRequest request,
  ) async {
    try {
      final resp = await _boardsApi.joinBoard(
        boardId: boardId,
        boardJoinRequest: request,
        idempotencyKey: _idempotencyKey('board-join'),
      );
      if (resp.statusCode == 202) {
        return BoardJoinOutcome.pending(
          BoardJoinPending(
            status: BoardJoinPendingStatusEnum.pendingApproval,
            boardId: boardId,
            memberKind: request.memberKind,
            memberId: request.memberId,
            peerRequestId: '',
          ),
        );
      }
      return BoardJoinOutcome.joined(resp.data!);
    } on DioException catch (e) {
      if (e.response?.statusCode == 202) {
        final raw = e.response?.data;
        if (raw is Map) {
          try {
            return BoardJoinOutcome.pending(
              BoardJoinPending.fromJson(Map<String, dynamic>.from(raw)),
            );
          } catch (_) {
            // Fall through to synthesized pending outcome with known request fields.
          }
        }
        return BoardJoinOutcome.pending(
          BoardJoinPending(
            status: BoardJoinPendingStatusEnum.pendingApproval,
            boardId: boardId,
            memberKind: request.memberKind,
            memberId: request.memberId,
            peerRequestId: '',
          ),
        );
      }
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to join board'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<void> leaveBoard(
    String boardId,
    BoardMemberKind memberKind,
    String memberId,
  ) async {
    try {
      await _boardsApi.leaveBoard(
        boardId: boardId,
        memberKind: memberKind,
        memberId: memberId,
        idempotencyKey: _idempotencyKey('board-leave'),
      );
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to leave board'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BoardMember> putSubscription(
    String boardId,
    BoardMemberKind memberKind,
    String memberId,
    BoardSubscriptionPutRequest request,
  ) async {
    try {
      final resp = await _boardsApi.putBoardSubscription(
        boardId: boardId,
        memberKind: memberKind,
        memberId: memberId,
        boardSubscriptionPutRequest: request,
        idempotencyKey: _idempotencyKey('board-sub'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to update subscription'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<AddressDirectoryEntry>> listAddresses() async {
    try {
      final resp = await _addressesApi.listAddressDirectory();
      return resp.data?.items ?? const <AddressDirectoryEntry>[];
    } on DioException {
      return const <AddressDirectoryEntry>[];
    }
  }

  Future<Attachment> addConversationAttachment(
    String conversationId,
    AddAttachmentRequest request,
  ) async {
    try {
      final resp = await _attachmentsApi.addConversationAttachment(
        conversationId: conversationId,
        addAttachmentRequest: request,
        idempotencyKey: _idempotencyKey('conv-attach'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to attach file'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<Uint8List> downloadAttachment(String attachmentId) async {
    try {
      final resp = await _attachmentsApi.downloadAttachment(
        attachmentId: attachmentId,
      );
      return resp.data ?? Uint8List(0);
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to download attachment'),
        statusCode: e.response?.statusCode,
      );
    }
  }
}

/// Typed repository for Agent DMs & Peer Policy (`S49`).
class DmsRepository {
  DmsRepository(HugoApi api)
      : _dmsApi = api.getDmsApi(),
        _addressesApi = api.getAddressesApi();

  final DmsApi _dmsApi;
  final AddressesApi _addressesApi;

  Future<List<DirectMessage>> listBotDirectMessages(String botId) async {
    try {
      final resp = await _dmsApi.listBotDirectMessages(botId: botId);
      return resp.data?.items ?? const <DirectMessage>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load direct messages'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<DirectMessageEntry>> listDirectMessageMessages(String dmId) async {
    try {
      final resp = await _dmsApi.listDirectMessageMessages(dmId: dmId);
      return resp.data?.items ?? const <DirectMessageEntry>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load DM messages'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<DirectMessageOpenResponse> openDirectMessage(
    DirectMessageOpenRequest request,
  ) async {
    try {
      await _addressesApi.resolveAddress(address: request.toAddress);
      final resp = await _dmsApi.openDirectMessage(
        directMessageOpenRequest: request,
        idempotencyKey: _idempotencyKey('dm-open'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to open direct message'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<DirectMessageSendResponse> sendDirectMessage(
    String dmId,
    DirectMessageSendRequest request,
  ) async {
    try {
      final resp = await _dmsApi.sendDirectMessage(
        dmId: dmId,
        directMessageSendRequest: request,
        idempotencyKey: _idempotencyKey('dm-send'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to send DM message'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<DirectMessage> closeDirectMessage(String dmId, {String? reason}) async {
    try {
      final resp = await _dmsApi.closeDirectMessage(
        dmId: dmId,
        directMessageCloseRequest: DirectMessageCloseRequest(reason: reason),
        idempotencyKey: _idempotencyKey('dm-close'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to close DM'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BotPeerPolicy> getBotPeerPolicy(String botId) async {
    try {
      final resp = await _dmsApi.getBotPeerPolicy(botId: botId);
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load peer policy'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BotPeerPolicy> putBotPeerPolicy(
    String botId,
    BotPeerPolicyPutRequest request,
  ) async {
    try {
      final resp = await _dmsApi.putBotPeerPolicy(
        botId: botId,
        botPeerPolicyPutRequest: request,
        idempotencyKey: _idempotencyKey('peer-policy'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to update peer policy'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<void> revokePeerGrant(String botId, String grantId) async {
    try {
      await _dmsApi.revokePeerGrant(
        botId: botId,
        grantId: grantId,
        idempotencyKey: _idempotencyKey('peer-grant-revoke'),
      );
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to revoke peer grant'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<PeerRequest>> listPeerRequests(
    String botId, {
    PeerRequestStatus? status,
  }) async {
    try {
      final resp = await _dmsApi.listPeerRequests(
        botId: botId,
        status: status,
      );
      return resp.data?.items ?? const <PeerRequest>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load peer requests'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<PeerRequest> decidePeerRequest(
    String requestId,
    PeerRequestDecision decision, {
    String? note,
  }) async {
    try {
      final resp = await _dmsApi.decidePeerRequest(
        requestId: requestId,
        peerRequestDecisionRequest: PeerRequestDecisionRequest(
          decision: decision,
          note: note,
        ),
        idempotencyKey: _idempotencyKey('peer-decision'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to decide peer request'),
        statusCode: e.response?.statusCode,
      );
    }
  }
}

/// Typed repository for Bot & Account KV (`S50`).
class KvRepository {
  KvRepository(HugoApi api) : _kvApi = api.getKvApi();

  final KvApi _kvApi;

  Future<List<KVEntry>> listKv({
    required KVNamespace namespace,
    String? botId,
    String? taskSlug,
  }) async {
    try {
      if (namespace == KVNamespace.account) {
        final resp = await _kvApi.listAccountKV();
        return resp.data?.items ?? const <KVEntry>[];
      }
      if (botId == null || botId.isEmpty) {
        throw const CollabApiException(
          'botId is required for bot and task KV namespaces',
        );
      }
      final botNs = namespace == KVNamespace.task
          ? KVBotNamespace.task
          : KVBotNamespace.bot;
      final resp = await _kvApi.listBotKV(
        botId: botId,
        namespace: botNs,
        taskSlug: namespace == KVNamespace.task ? taskSlug : null,
      );
      return resp.data?.items ?? const <KVEntry>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load KV entries'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<KVEntry> putKv({
    required KVNamespace namespace,
    String? botId,
    required String key,
    required KVPutRequest request,
    String? taskSlug,
  }) async {
    try {
      if (namespace == KVNamespace.account) {
        final resp = await _kvApi.putAccountKV(
          key: key,
          kVPutRequest: request,
          idempotencyKey: _idempotencyKey('kv-put'),
        );
        return resp.data!;
      }
      if (botId == null || botId.isEmpty) {
        throw const CollabApiException(
          'botId is required for bot and task KV namespaces',
        );
      }
      final botNs = namespace == KVNamespace.task
          ? KVBotNamespace.task
          : KVBotNamespace.bot;
      final resp = await _kvApi.putBotKV(
        botId: botId,
        key: key,
        namespace: botNs,
        taskSlug: namespace == KVNamespace.task ? taskSlug : null,
        kVPutRequest: request,
        idempotencyKey: _idempotencyKey('kv-put'),
      );
      return resp.data!;
    } on DioException catch (e) {
      if (e.response?.statusCode == 409) {
        KVEntry? latest;
        try {
          if (namespace == KVNamespace.account) {
            latest = (await _kvApi.getAccountKV(key: key)).data;
          } else if (botId != null && botId.isNotEmpty) {
            final botNs = namespace == KVNamespace.task
                ? KVBotNamespace.task
                : KVBotNamespace.bot;
            latest = (await _kvApi.getBotKV(
              botId: botId,
              key: key,
              namespace: botNs,
              taskSlug: namespace == KVNamespace.task ? taskSlug : null,
            ))
                .data;
          }
        } catch (_) {
          // Best-effort fetch of latest value on conflict.
        }
        throw KvConflictException(
          _dioErrorMessage(e, 'Version conflict saving "$key"'),
          latestEntry: latest,
        );
      }
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to save KV entry'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<void> deleteKv({
    required KVNamespace namespace,
    String? botId,
    required String key,
    String? taskSlug,
  }) async {
    try {
      if (namespace == KVNamespace.account) {
        await _kvApi.deleteAccountKV(
          key: key,
          idempotencyKey: _idempotencyKey('kv-del'),
        );
        return;
      }
      if (botId == null || botId.isEmpty) {
        throw const CollabApiException(
          'botId is required for bot and task KV namespaces',
        );
      }
      final botNs = namespace == KVNamespace.task
          ? KVBotNamespace.task
          : KVBotNamespace.bot;
      await _kvApi.deleteBotKV(
        botId: botId,
        key: key,
        namespace: botNs,
        taskSlug: namespace == KVNamespace.task ? taskSlug : null,
        idempotencyKey: _idempotencyKey('kv-del'),
      );
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to delete KV entry'),
        statusCode: e.response?.statusCode,
      );
    }
  }
}

/// Typed repository for Calendar & Clock (`S50`).
class CalendarRepository {
  CalendarRepository(HugoApi api) : _calendarApi = api.getCalendarApi();

  final CalendarApi _calendarApi;

  Future<CalendarNow> getCalendarNow({String? botId}) async {
    try {
      final resp = await _calendarApi.getCalendarNow(botId: botId);
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load calendar clock'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<CalendarEvent>> listEvents({
    String? botId,
    DateTime? from,
    DateTime? to,
  }) async {
    try {
      final resp = await _calendarApi.listCalendarEvents(
        botId: botId,
        from: from,
        to: to,
        includeProjected: true,
      );
      return resp.data?.items ?? const <CalendarEvent>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load calendar events'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<CalendarEvent> createEvent(CalendarEventCreateRequest request) async {
    try {
      final resp = await _calendarApi.createCalendarEvent(
        calendarEventCreateRequest: request,
        idempotencyKey: _idempotencyKey('cal-create'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to create calendar event'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<CalendarEvent> updateEvent(
    String eventId,
    CalendarEventUpdateRequest request,
  ) async {
    try {
      final resp = await _calendarApi.updateCalendarEvent(
        eventId: eventId,
        calendarEventUpdateRequest: request,
        idempotencyKey: _idempotencyKey('cal-update'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to update calendar event'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<CalendarEvent> cancelEvent(
    String eventId, {
    int? expectedVersion,
  }) async {
    try {
      final resp = await _calendarApi.cancelCalendarEvent(
        eventId: eventId,
        calendarCancelRequest: CalendarCancelRequest(
          expectedVersion: expectedVersion,
        ),
        idempotencyKey: _idempotencyKey('cal-cancel'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to cancel calendar event'),
        statusCode: e.response?.statusCode,
      );
    }
  }
}

/// Typed repository for Run Transfers, Task Names, Attachments, and Routine Outputs (`S51`).
class TransfersAndAttachmentsRepository {
  TransfersAndAttachmentsRepository(HugoApi api)
      : _transfersApi = api.getTransfersApi(),
        _attachmentsApi = api.getAttachmentsApi(),
        _addressesApi = api.getAddressesApi(),
        _runsApi = api.getRunsApi();

  final TransfersApi _transfersApi;
  final AttachmentsApi _attachmentsApi;
  final AddressesApi _addressesApi;
  final RunsApi _runsApi;

  Future<Run> getRun(String runId) async {
    try {
      final resp = await _runsApi.getRun(runId: runId);
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load run details'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<RunTransfer>> listRunTransfers(String runId) async {
    try {
      final resp = await _transfersApi.listRunTransfers(runId: runId);
      return resp.data?.items ?? const <RunTransfer>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load run transfers'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<RunTransfer> createRunTransfer(
    String runId,
    CreateRunTransferRequest request,
  ) async {
    try {
      final resp = await _transfersApi.createRunTransfer(
        runId: runId,
        createRunTransferRequest: request,
        idempotencyKey: _idempotencyKey('run-transfer'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to create run transfer'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<RunTransfer> cancelRunTransfer(String transferId) async {
    try {
      final resp = await _transfersApi.cancelRunTransfer(
        transferId: transferId,
        idempotencyKey: _idempotencyKey('transfer-cancel'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to cancel run transfer'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<RunTransferBatch> transferBotTasks(
    String botId,
    TransferBotTasksRequest request,
  ) async {
    try {
      final resp = await _transfersApi.transferBotTasks(
        botId: botId,
        transferBotTasksRequest: request,
        idempotencyKey: _idempotencyKey('bot-transfer-all'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to transfer bot tasks'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<BotTask> setRunTaskName(String runId, String taskName) async {
    try {
      final resp = await _addressesApi.setRunTaskName(
        runId: runId,
        runTaskNamePutRequest: RunTaskNamePutRequest(taskName: taskName),
        idempotencyKey: _idempotencyKey('task-name'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to name run task'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<Attachment>> listRunAttachments(String runId) async {
    try {
      final resp = await _attachmentsApi.listRunAttachments(runId: runId);
      return resp.data?.items ?? const <Attachment>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load attachments'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<Attachment> addRunAttachment(
    String runId,
    AddAttachmentRequest request,
  ) async {
    try {
      final resp = await _attachmentsApi.addRunAttachment(
        runId: runId,
        addAttachmentRequest: request,
        idempotencyKey: _idempotencyKey('run-attach'),
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to add attachment'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<Uint8List> downloadAttachment(String attachmentId) async {
    try {
      final resp = await _attachmentsApi.downloadAttachment(
        attachmentId: attachmentId,
      );
      return resp.data ?? Uint8List(0);
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to download attachment'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<void> deleteAttachment(String attachmentId) async {
    try {
      await _attachmentsApi.deleteAttachment(
        attachmentId: attachmentId,
        idempotencyKey: _idempotencyKey('att-del'),
      );
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to delete attachment'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<RoutineRunOutput> getRoutineRunOutput(
    String routineId,
    String fireId,
  ) async {
    try {
      final resp = await _attachmentsApi.getRoutineRunOutput(
        routineId: routineId,
        fireId: fireId,
      );
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load routine run output'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<Attachment>> listRoutineAttachments(
    String routineId, {
    AttachmentDirection? direction,
  }) async {
    try {
      final resp = await _attachmentsApi.listRoutineAttachments(
        routineId: routineId,
        direction: direction,
      );
      return resp.data?.items ?? const <Attachment>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load routine attachments'),
        statusCode: e.response?.statusCode,
      );
    }
  }

  Future<List<Attachment>> putRoutineAttachments(
    String routineId,
    List<AddAttachmentRequest> items,
  ) async {
    try {
      final resp = await _attachmentsApi.putRoutineAttachments(
        routineId: routineId,
        putRoutineAttachmentsRequest: PutRoutineAttachmentsRequest(items: items),
        idempotencyKey: _idempotencyKey('rt-attach'),
      );
      return resp.data?.items ?? const <Attachment>[];
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to save routine attachments'),
        statusCode: e.response?.statusCode,
      );
    }
  }
}

/// Typed repository for Run Prompt Pack Inspection (`CAP-COLLAB-UI-05`).
class PromptsRepository {
  PromptsRepository(HugoApi api) : _promptsApi = api.getPromptsApi();

  final PromptsApi _promptsApi;

  Future<RunPromptPack> getRunPromptPack(String runId) async {
    try {
      final resp = await _promptsApi.getRunPromptPack(runId: runId);
      return resp.data!;
    } on DioException catch (e) {
      throw CollabApiException(
        _dioErrorMessage(e, 'Failed to load run prompt pack'),
        statusCode: e.response?.statusCode,
      );
    }
  }
}

// -----------------------------------------------------------------------------
// Riverpod Providers
// -----------------------------------------------------------------------------

final collabFilePickerProvider = Provider<CollabFilePicker>(
  (ref) => _defaultCollabFilePicker,
);

final collabFileSaverProvider = Provider<CollabFileSaver>(
  (ref) => _defaultCollabFileSaver,
);

final collabBlobsRepositoryProvider = Provider<CollabBlobsRepository>((ref) {
  final repo = CollabBlobsRepository(ref.watch(hugoApiProvider));
  ref.onDispose(repo.close);
  return repo;
});

final boardsRepositoryProvider = Provider<BoardsRepository>(
  (ref) => BoardsRepository(ref.watch(hugoApiProvider)),
);

final dmsRepositoryProvider = Provider<DmsRepository>(
  (ref) => DmsRepository(ref.watch(hugoApiProvider)),
);

final kvRepositoryProvider = Provider<KvRepository>(
  (ref) => KvRepository(ref.watch(hugoApiProvider)),
);

final calendarRepositoryProvider = Provider<CalendarRepository>(
  (ref) => CalendarRepository(ref.watch(hugoApiProvider)),
);

final transfersAndAttachmentsRepositoryProvider =
    Provider<TransfersAndAttachmentsRepository>(
  (ref) => TransfersAndAttachmentsRepository(ref.watch(hugoApiProvider)),
);

final promptsRepositoryProvider = Provider<PromptsRepository>(
  (ref) => PromptsRepository(ref.watch(hugoApiProvider)),
);

/// Caller's user ULID for `joinBoard` self-join: `AuthState.userId` when set,
/// else `GET /api/v1/me` (token restores do not carry the user id; `D-096`, `G-CR018-24`).
final collabCurrentUserIdProvider =
    FutureProvider.autoDispose<String?>((ref) async {
  final auth = ref.watch(authStateProvider);
  if (!auth.isSignedIn) return null;
  if (isUlid(auth.userId)) return auth.userId!.trim();
  final meApi = ref.watch(hugoApiProvider).getMeApi();
  try {
    final me = (await meApi.getMe()).data;
    for (final candidate in <String?>[me?.userId, me?.id]) {
      if (isUlid(candidate)) return candidate!.trim();
    }
  } on DioException catch (e) {
    final status = e.response?.statusCode;
    if (status == 401 || status == 403 || status == 404) {
      return null;
    }
    rethrow;
  }
  return null;
});

/// Real connectivity provider bridging [connectivityStatusProvider] (`X9`).
final collabOnlineProvider = Provider<bool>(
  (ref) => ref.watch(connectivityStatusProvider) == ConnectivityStatus.online,
);

/// Push-driven refresh stream bridging `/api/v1/events` into collaboration screens.
/// Filters strictly to collaboration event types (`A12`) and wraps each event in
/// [CollabPushEvent] with a monotonic sequence number so Riverpod 3 never drops
/// consecutive same-type events (`R2-1`).
final collabPushRefreshProvider =
    StreamProvider.autoDispose<CollabPushEvent>((ref) {
  final accountId = ref.watch(authStateProvider.select((s) => s.accountId));
  if (accountId.isEmpty) {
    return const Stream<CollabPushEvent>.empty();
  }
  final client = ref.watch(eventStreamClientProvider);
  var seq = 0;
  return client
      .subscribe(EventSubscriptionScope.account(accountId))
      .where((event) => kCollabPushEventTypes.contains(event.type))
      .map((event) => CollabPushEvent(++seq, event.type));
});
