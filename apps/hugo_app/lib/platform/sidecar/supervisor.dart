import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path/path.dart' as p;

import '../../data/api_provider.dart';
import '../../data/logging.dart';
import '../build_info.dart';
import 'version_check.dart';

/// Default loopback address used by `hugod serve` (`internal/bot/app/app.go`).
const String kDefaultHugodListenAddr = '127.0.0.1:7717';

/// Default maximum wait for a freshly spawned `hugod` to report healthy (AC-1).
const Duration kDefaultSidecarStartupTimeout = Duration(seconds: 5);

/// Operating system and executable context used to locate the bundled `hugod`.
@immutable
class SidecarPlatformContext {
  const SidecarPlatformContext({
    required this.operatingSystem,
    required this.resolvedExecutable,
    required this.currentDirectory,
    required this.environment,
  });

  factory SidecarPlatformContext.current() {
    return SidecarPlatformContext(
      operatingSystem: Platform.operatingSystem,
      resolvedExecutable: Platform.resolvedExecutable,
      currentDirectory: Directory.current.path,
      environment: Platform.environment,
    );
  }

  final String operatingSystem;
  final String resolvedExecutable;
  final String currentDirectory;
  final Map<String, String> environment;

  bool get isDesktop =>
      operatingSystem == 'macos' ||
      operatingSystem == 'linux' ||
      operatingSystem == 'windows';

  bool get supportsUnixSockets =>
      operatingSystem == 'macos' || operatingSystem == 'linux';
}

typedef FileExistsPredicate = bool Function(String path);

bool _defaultFileExists(String path) {
  try {
    return FileSystemEntity.typeSync(path) == FileSystemEntityType.file;
  } on FileSystemException {
    return false;
  }
}

/// Returns ordered candidate paths for the bundled `hugod` binary on the active
/// desktop platform (`macos`, `linux`, `windows`).
List<String> bundledHugodCandidates(SidecarPlatformContext platform) {
  if (!platform.isDesktop) return const <String>[];

  final isWindows = platform.operatingSystem == 'windows';
  final pathCtx = isWindows ? p.windows : p.posix;
  final binaryName = isWindows ? 'hugod.exe' : 'hugod';
  final candidates = <String>[];

  final override = platform.environment['HUGOD_BIN']?.trim();
  if (override != null && override.isNotEmpty) {
    candidates.add(override);
  }

  final exeDir = pathCtx.dirname(platform.resolvedExecutable);
  switch (platform.operatingSystem) {
    case 'macos':
      // Standard macOS .app bundle layout: Contents/MacOS/<app> ->
      // Contents/Helpers/hugod, Contents/Resources/hugod, Contents/MacOS/hugod.
      candidates.addAll(<String>[
        pathCtx.normalize(pathCtx.join(exeDir, '..', 'Helpers', binaryName)),
        pathCtx.normalize(pathCtx.join(exeDir, '..', 'Resources', binaryName)),
        pathCtx.normalize(pathCtx.join(exeDir, binaryName)),
      ]);
    case 'linux':
      // AppImage / bundle side-by-side and Debian package locations.
      candidates.addAll(<String>[
        pathCtx.normalize(pathCtx.join(exeDir, binaryName)),
        pathCtx.normalize(
          pathCtx.join(exeDir, '..', 'lib', 'hugo', binaryName),
        ),
        pathCtx.normalize(pathCtx.join(exeDir, '..', 'libexec', binaryName)),
        '/usr/lib/hugo/$binaryName',
        '/usr/libexec/$binaryName',
        '/usr/bin/$binaryName',
      ]);
    case 'windows':
      candidates.addAll(<String>[
        pathCtx.normalize(pathCtx.join(exeDir, binaryName)),
        pathCtx.normalize(pathCtx.join(exeDir, 'bin', binaryName)),
      ]);
  }

  // Local developer checkout fallback (`make build` emits `dist/<os>_<arch>/`).
  final archCandidates = isWindows
      ? const <String>['windows_amd64', 'windows_arm64']
      : platform.operatingSystem == 'macos'
          ? const <String>['darwin_arm64', 'darwin_amd64']
          : const <String>['linux_amd64', 'linux_arm64'];
  for (final target in archCandidates) {
    candidates.add(
      pathCtx.normalize(
        pathCtx.join(platform.currentDirectory, 'dist', target, binaryName),
      ),
    );
  }

  final seen = <String>{};
  return <String>[
    for (final c in candidates)
      if (seen.add(c)) c,
  ];
}

/// Locates the bundled `hugod` binary for the current desktop platform.
String? locateBundledHugod({
  SidecarPlatformContext? platform,
  FileExistsPredicate fileExists = _defaultFileExists,
}) {
  final ctx = platform ?? SidecarPlatformContext.current();
  for (final candidate in bundledHugodCandidates(ctx)) {
    if (fileExists(candidate)) {
      return candidate;
    }
  }
  return null;
}

typedef BundledHugodLocator = String? Function();

/// Result of probing `GET /healthz` on a local `hugod` endpoint.
@immutable
class SidecarHealthSnapshot {
  const SidecarHealthSnapshot({
    required this.healthy,
    this.service,
    this.version,
    this.commit,
    this.endpoint,
    this.error,
  });

  const SidecarHealthSnapshot.unhealthy(String reason)
      : healthy = false,
        service = null,
        version = null,
        commit = null,
        endpoint = null,
        error = reason;

  final bool healthy;
  final String? service;
  final String? version;
  final String? commit;
  final HugoEndpoint? endpoint;
  final String? error;
}

/// Probes `hugod`'s `/healthz` over the configured local IPC socket or loopback.
abstract interface class SidecarHealthProbe {
  Future<SidecarHealthSnapshot> probe(
    HugoEndpoint endpoint, {
    Duration timeout = const Duration(milliseconds: 500),
  });
}

/// Production HTTP probe over Unix domain socket (macOS/Linux) or loopback TCP
/// (Windows / fallback), verifying `GET /healthz` status, service identity, and
/// `X-Hugo-Version` / body version consistency.
class DefaultSidecarHealthProbe implements SidecarHealthProbe {
  const DefaultSidecarHealthProbe();

  @override
  Future<SidecarHealthSnapshot> probe(
    HugoEndpoint endpoint, {
    Duration timeout = const Duration(milliseconds: 500),
  }) async {
    if (endpoint.mode == HugoEndpointMode.localSocket) {
      final socketPath = endpoint.unixSocketPath;
      if (socketPath == null || socketPath.isEmpty) {
        return const SidecarHealthSnapshot.unhealthy('socket path is empty');
      }
      if (FileSystemEntity.typeSync(socketPath) ==
          FileSystemEntityType.notFound) {
        return const SidecarHealthSnapshot.unhealthy('socket not present');
      }
    }

    final client = createHugoHttpClient(endpoint)..connectionTimeout = timeout;
    try {
      final uri = endpoint.baseUri.resolve('/healthz');
      final request = await client.getUrl(uri).timeout(timeout);
      request.headers.set(HttpHeaders.acceptHeader, 'application/json');
      final response = await request.close().timeout(timeout);
      final rawBody =
          await response.transform(utf8.decoder).join().timeout(timeout);

      if (response.statusCode != HttpStatus.ok) {
        return SidecarHealthSnapshot.unhealthy(
          'healthz HTTP ${response.statusCode}',
        );
      }

      final decoded = jsonDecode(rawBody);
      if (decoded is! Map) {
        return const SidecarHealthSnapshot.unhealthy('invalid healthz JSON');
      }
      final status = decoded['status']?.toString();
      final service = decoded['service']?.toString();
      if (status != 'ok' || service != 'hugod') {
        return SidecarHealthSnapshot.unhealthy(
          'unexpected healthz payload status=$status service=$service',
        );
      }

      final headerVersion = response.headers.value('x-hugo-version');
      final bodyVersion = decoded['version']?.toString();
      final resolvedVersion = extractDaemonVersion(
        headerVersion: headerVersion,
        bodyVersion: bodyVersion,
      );
      final commit = response.headers.value('x-hugo-commit') ??
          decoded['shortHash']?.toString() ??
          decoded['commit']?.toString();

      return SidecarHealthSnapshot(
        healthy: true,
        service: service,
        version: resolvedVersion,
        commit: commit,
        endpoint: endpoint,
      );
    } on TimeoutException {
      return const SidecarHealthSnapshot.unhealthy('healthz probe timed out');
    } on SocketException catch (e) {
      return SidecarHealthSnapshot.unhealthy('socket error: ${e.message}');
    } on HttpException catch (e) {
      return SidecarHealthSnapshot.unhealthy('http error: ${e.message}');
    } on FormatException {
      return const SidecarHealthSnapshot.unhealthy('malformed healthz JSON');
    } finally {
      client.close(force: true);
    }
  }
}

/// Handle to a spawned `hugod` OS process.
abstract interface class SidecarProcessHandle {
  int get pid;
  Future<int> get exitCode;
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]);
}

class _IoSidecarProcessHandle implements SidecarProcessHandle {
  _IoSidecarProcessHandle(this._process) {
    // Drain stdout/stderr so the daemon never blocks on full OS pipes and
    // never writes untrusted daemon output into app logs.
    _process.stdout.drain<void>().ignore();
    _process.stderr.drain<void>().ignore();
  }

  final Process _process;

  @override
  int get pid => _process.pid;

  @override
  Future<int> get exitCode => _process.exitCode;

  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) =>
      _process.kill(signal);
}

/// Spawns `hugod` with platform arguments and environment.
abstract interface class SidecarProcessRunner {
  Future<SidecarProcessHandle> start(
    String executable,
    List<String> arguments, {
    Map<String, String>? environment,
  });
}

class DefaultSidecarProcessRunner implements SidecarProcessRunner {
  const DefaultSidecarProcessRunner();

  @override
  Future<SidecarProcessHandle> start(
    String executable,
    List<String> arguments, {
    Map<String, String>? environment,
  }) async {
    final process = await Process.start(
      executable,
      arguments,
      environment: environment,
    );
    return _IoSidecarProcessHandle(process);
  }
}

/// Lifecycle phase of [SidecarSupervisor].
enum SidecarStatus {
  stopped,
  starting,
  running,
  attached,
  restarting,
  versionMismatch,
  failed,
}

/// Ownership mode of the active `hugod` instance.
enum SidecarOwnership {
  none,
  managed,
  attached,
}

/// Immutable status snapshot exposed by [SidecarSupervisor].
@immutable
class SidecarState {
  const SidecarState({
    required this.status,
    this.ownership = SidecarOwnership.none,
    this.endpoint,
    this.daemonVersion,
    this.versionCheck,
    this.updatePrompt,
    this.restartAttempts = 0,
    this.lastError,
    this.pid,
  });

  const SidecarState.stopped()
      : status = SidecarStatus.stopped,
        ownership = SidecarOwnership.none,
        endpoint = null,
        daemonVersion = null,
        versionCheck = null,
        updatePrompt = null,
        restartAttempts = 0,
        lastError = null,
        pid = null;

  final SidecarStatus status;
  final SidecarOwnership ownership;
  final HugoEndpoint? endpoint;
  final String? daemonVersion;
  final SidecarVersionCheckResult? versionCheck;
  final String? updatePrompt;
  final int restartAttempts;
  final String? lastError;
  final int? pid;

  /// True only when a compatible local daemon is verified healthy and usable.
  bool get isUsable =>
      (status == SidecarStatus.running || status == SidecarStatus.attached) &&
      endpoint != null;

  /// True when a version-mismatched daemon was detected and refused.
  bool get showsUpdatePrompt =>
      status == SidecarStatus.versionMismatch &&
      updatePrompt != null &&
      updatePrompt!.isNotEmpty;

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is SidecarState &&
          other.status == status &&
          other.ownership == ownership &&
          other.endpoint == endpoint &&
          other.daemonVersion == daemonVersion &&
          other.versionCheck == versionCheck &&
          other.updatePrompt == updatePrompt &&
          other.restartAttempts == restartAttempts &&
          other.lastError == lastError &&
          other.pid == pid;

  @override
  int get hashCode => Object.hash(
        status,
        ownership,
        endpoint,
        daemonVersion,
        versionCheck,
        updatePrompt,
        restartAttempts,
        lastError,
        pid,
      );

  @override
  String toString() =>
      'SidecarState(status: $status, ownership: $ownership, '
      'endpoint: $endpoint, daemonVersion: $daemonVersion, '
      'restartAttempts: $restartAttempts, lastError: $lastError)';
}

/// Configuration for [SidecarSupervisor].
@immutable
class SidecarConfig {
  const SidecarConfig({
    this.socketPath,
    this.dataDir,
    this.listenAddr = kDefaultHugodListenAddr,
    this.startupTimeout = kDefaultSidecarStartupTimeout,
    this.healthPollInterval = const Duration(milliseconds: 50),
    this.healthProbeTimeout = const Duration(milliseconds: 500),
    this.shutdownTimeout = const Duration(seconds: 5),
    this.initialBackoff = const Duration(milliseconds: 250),
    this.maxBackoff = const Duration(seconds: 10),
    this.maxRestartAttempts = 5,
    this.stableRunResetDuration = const Duration(seconds: 30),
    this.healthMonitorInterval,
  });

  final String? socketPath;
  final String? dataDir;
  final String listenAddr;
  final Duration startupTimeout;
  final Duration healthPollInterval;
  final Duration healthProbeTimeout;
  final Duration shutdownTimeout;
  final Duration initialBackoff;
  final Duration maxBackoff;
  final int maxRestartAttempts;
  final Duration stableRunResetDuration;
  final Duration? healthMonitorInterval;
}

typedef DelayFunction = Future<void> Function(Duration duration);
typedef SidecarEndpointCallback = void Function(HugoEndpoint? endpoint);

/// Supervises the desktop `hugod` sidecar: attaches to an already-running
/// compatible service, or locates and launches the bundled platform binary,
/// verifies `/healthz` over the local socket within 5 s, refuses daemons of a
/// differing `Major.Minor.Rel` line with an update prompt, and restarts a
/// crashed managed child with capped exponential backoff.
class SidecarSupervisor {
  SidecarSupervisor({
    required this.buildInfo,
    this.config = const SidecarConfig(),
    SidecarPlatformContext? platform,
    BundledHugodLocator? binaryLocator,
    SidecarHealthProbe? healthProbe,
    SidecarProcessRunner? processRunner,
    HugoDataLogger? logger,
    this.onEndpointChanged,
    DelayFunction? delay,
    DateTime Function()? clock,
    Random? random,
  })  : _platform = platform ?? SidecarPlatformContext.current(),
        _binaryLocator = binaryLocator ??
            (() => locateBundledHugod(
                  platform: platform ?? SidecarPlatformContext.current(),
                )),
        _healthProbe = healthProbe ?? const DefaultSidecarHealthProbe(),
        _processRunner = processRunner ?? const DefaultSidecarProcessRunner(),
        _logger = logger ?? const NoopHugoDataLogger(),
        _delay = delay ?? Future<void>.delayed,
        _clock = clock ?? DateTime.now,
        _random = random ?? Random.secure();

  static const String logEventName = 'uif.uif_sidecar';

  final UiBuildInfo buildInfo;
  final SidecarConfig config;
  final SidecarPlatformContext _platform;
  final BundledHugodLocator _binaryLocator;
  final SidecarHealthProbe _healthProbe;
  final SidecarProcessRunner _processRunner;
  final HugoDataLogger _logger;
  final SidecarEndpointCallback? onEndpointChanged;
  final DelayFunction _delay;
  final DateTime Function() _clock;
  final Random _random;

  final StreamController<SidecarState> _stateController =
      StreamController<SidecarState>.broadcast();

  SidecarState _state = const SidecarState.stopped();
  SidecarProcessHandle? _child;
  DateTime? _childHealthySince;
  Timer? _healthMonitorTimer;
  Future<SidecarState>? _startInFlight;
  int _generation = 0;
  bool _disposed = false;
  bool _stopping = false;

  SidecarState get state => _state;
  Stream<SidecarState> get states => _stateController.stream;

  /// Resolves the local IPC endpoint (POSIX Unix socket or loopback fallback).
  HugoEndpoint resolveLocalEndpoint() {
    final socketPath = config.socketPath ??
        defaultHugodSocketPath(
          env: _platform.environment,
          supportsUnixSockets: _platform.supportsUnixSockets,
        );
    if (socketPath != null &&
        socketPath.isNotEmpty &&
        _platform.supportsUnixSockets) {
      return HugoEndpoint.localSocket(socketPath);
    }
    return HugoEndpoint.localLoopback(Uri.parse('http://${config.listenAddr}'));
  }

  /// Computes capped exponential backoff for 1-indexed [attempt].
  Duration backoffForAttempt(int attempt) {
    final shift = (attempt - 1).clamp(0, 20);
    final rawMs = config.initialBackoff.inMilliseconds * (1 << shift);
    final clampedMs = min(rawMs, config.maxBackoff.inMilliseconds);
    return Duration(milliseconds: clampedMs);
  }

  /// Ensures a compatible `hugod` daemon is running (attaching if already live,
  /// otherwise launching the bundled platform binary and waiting up to
  /// [SidecarConfig.startupTimeout] for `/healthz` over the socket).
  Future<SidecarState> start() async {
    if (_disposed) {
      throw StateError('SidecarSupervisor has been disposed');
    }
    if (_state.isUsable) {
      return _state;
    }
    final inFlight = _startInFlight;
    if (inFlight != null) {
      return inFlight;
    }

    _stopping = false;
    final generation = ++_generation;
    final future = _startInternal(generation: generation, restartAttempts: 0);
    _startInFlight = future;
    try {
      return await future;
    } finally {
      if (identical(_startInFlight, future)) {
        _startInFlight = null;
      }
    }
  }

  Future<SidecarState> _startInternal({
    required int generation,
    required int restartAttempts,
  }) async {
    if (_isStale(generation)) return _state;

    final localEndpoint = resolveLocalEndpoint();
    _transition(
      SidecarState(
        status: restartAttempts > 0
            ? SidecarStatus.restarting
            : SidecarStatus.starting,
        restartAttempts: restartAttempts,
      ),
    );

    // 1. Check whether an installed/external hugod service is already running.
    final preProbe = await _healthProbe.probe(
      localEndpoint,
      timeout: config.healthProbeTimeout,
    );
    if (_isStale(generation)) return _state;

    if (preProbe.healthy) {
      return _evaluateAndActivate(
        generation: generation,
        probe: preProbe,
        endpoint: localEndpoint,
        ownership: SidecarOwnership.attached,
        restartAttempts: 0,
      );
    }

    // 2. No daemon running: locate and launch the bundled platform binary.
    final binaryPath = _binaryLocator();
    if (binaryPath == null || binaryPath.isEmpty) {
      onEndpointChanged?.call(null);
      _log(
        level: 'warn',
        msg: 'bundled hugod binary not found',
        outcome: 'binary_not_found',
      );
      return _transition(
        SidecarState(
          status: SidecarStatus.failed,
          restartAttempts: restartAttempts,
          lastError: 'Bundled hugod binary not found for ${_platform.operatingSystem}.',
        ),
      );
    }

    final args = _buildServeArguments(localEndpoint);
    SidecarProcessHandle child;
    try {
      child = await _processRunner.start(binaryPath, args);
    } catch (err) {
      onEndpointChanged?.call(null);
      _log(
        level: 'warn',
        msg: 'failed to spawn bundled hugod',
        outcome: 'spawn_failed',
      );
      return _transition(
        SidecarState(
          status: SidecarStatus.failed,
          restartAttempts: restartAttempts,
          lastError: 'Failed to launch hugod: $err',
        ),
      );
    }

    if (_isStale(generation)) {
      await _terminateProcess(child);
      return _state;
    }

    _child = child;
    int? earlyExitCode;
    final exitFuture = child.exitCode.then((int code) {
      earlyExitCode = code;
      return code;
    });

    // 3. Poll /healthz over the local socket until healthy or startupTimeout.
    final deadline = _clock().add(config.startupTimeout);
    SidecarHealthSnapshot lastProbe =
        const SidecarHealthSnapshot.unhealthy('starting');

    while (!_isStale(generation)) {
      if (earlyExitCode != null) {
        _child = null;
        return _handleUnexpectedExit(
          generation: generation,
          exitCode: earlyExitCode!,
          previousAttempts: restartAttempts,
        );
      }

      lastProbe = await _healthProbe.probe(
        localEndpoint,
        timeout: config.healthProbeTimeout,
      );
      if (_isStale(generation)) {
        await _terminateProcess(child);
        return _state;
      }

      if (lastProbe.healthy) {
        final nextState = await _evaluateAndActivate(
          generation: generation,
          probe: lastProbe,
          endpoint: localEndpoint,
          ownership: SidecarOwnership.managed,
          restartAttempts: restartAttempts,
          child: child,
        );
        if (nextState.status == SidecarStatus.running) {
          _watchManagedChild(
            generation: generation,
            child: child,
            exitFuture: exitFuture,
          );
        }
        return nextState;
      }

      if (!_clock().isBefore(deadline)) {
        break;
      }
      await _delay(config.healthPollInterval);
    }

    if (_isStale(generation)) {
      await _terminateProcess(child);
      return _state;
    }

    // Startup health check timed out: terminate child and fail cleanly.
    _child = null;
    await _terminateProcess(child);
    onEndpointChanged?.call(null);
    _log(
      level: 'warn',
      msg: 'hugod startup health check timed out',
      outcome: 'startup_timeout',
    );
    return _transition(
      SidecarState(
        status: SidecarStatus.failed,
        restartAttempts: restartAttempts,
        lastError:
            'hugod did not become healthy within ${config.startupTimeout.inSeconds}s '
            '(${lastProbe.error ?? 'unreachable'}).',
      ),
    );
  }

  Future<SidecarState> _evaluateAndActivate({
    required int generation,
    required SidecarHealthSnapshot probe,
    required HugoEndpoint endpoint,
    required SidecarOwnership ownership,
    required int restartAttempts,
    SidecarProcessHandle? child,
  }) async {
    final versionCheck = checkSidecarBuildInfo(
      appBuildInfo: buildInfo,
      daemonVersion: probe.version,
    );

    if (!versionCheck.isCompatible) {
      if (ownership == SidecarOwnership.managed && child != null) {
        _child = null;
        await _terminateProcess(child);
      }
      onEndpointChanged?.call(null);
      _log(
        level: 'warn',
        msg: 'refused hugod due to version mismatch',
        outcome: versionCheck.requiresUpdatePrompt
            ? 'version_mismatch'
            : 'version_invalid',
      );
      return _transition(
        SidecarState(
          status: versionCheck.requiresUpdatePrompt
              ? SidecarStatus.versionMismatch
              : SidecarStatus.failed,
          ownership: SidecarOwnership.none,
          endpoint: null,
          daemonVersion: probe.version,
          versionCheck: versionCheck,
          updatePrompt: versionCheck.updatePrompt,
          restartAttempts: restartAttempts,
          lastError: versionCheck.reason,
        ),
      );
    }

    if (ownership == SidecarOwnership.managed) {
      _childHealthySince = _clock();
    }

    final activeStatus = ownership == SidecarOwnership.attached
        ? SidecarStatus.attached
        : SidecarStatus.running;
    final nextState = _transition(
      SidecarState(
        status: activeStatus,
        ownership: ownership,
        endpoint: endpoint,
        daemonVersion: probe.version,
        versionCheck: versionCheck,
        restartAttempts: restartAttempts,
        pid: child?.pid,
      ),
    );

    onEndpointChanged?.call(endpoint);
    _log(
      level: 'info',
      msg: ownership == SidecarOwnership.attached
          ? 'attached to running hugod service'
          : 'bundled hugod running and healthy',
      outcome: ownership == SidecarOwnership.attached ? 'attached' : 'running',
    );
    _startHealthMonitor(generation: generation, endpoint: endpoint);
    return nextState;
  }

  void _watchManagedChild({
    required int generation,
    required SidecarProcessHandle child,
    required Future<int> exitFuture,
  }) {
    unawaited(
      exitFuture.then((int code) async {
        if (_isStale(generation) || !identical(_child, child)) {
          return;
        }
        _child = null;
        _healthMonitorTimer?.cancel();
        _healthMonitorTimer = null;

        final healthySince = _childHealthySince;
        _childHealthySince = null;
        final wasStable = healthySince != null &&
            _clock().difference(healthySince) >= config.stableRunResetDuration;
        final prevAttempts = wasStable ? 0 : _state.restartAttempts;

        await _handleUnexpectedExit(
          generation: generation,
          exitCode: code,
          previousAttempts: prevAttempts,
        );
      }),
    );
  }

  Future<SidecarState> _handleUnexpectedExit({
    required int generation,
    required int exitCode,
    required int previousAttempts,
  }) async {
    if (_isStale(generation)) return _state;

    onEndpointChanged?.call(null);
    final nextAttempt = previousAttempts + 1;

    if (nextAttempt > config.maxRestartAttempts) {
      _log(
        level: 'warn',
        msg: 'hugod restart limit exceeded',
        outcome: 'restart_exhausted',
      );
      return _transition(
        SidecarState(
          status: SidecarStatus.failed,
          restartAttempts: previousAttempts,
          lastError:
              'hugod exited (code $exitCode) and exceeded ${config.maxRestartAttempts} restart attempts.',
        ),
      );
    }

    final backoff = backoffForAttempt(nextAttempt);
    _log(
      level: 'warn',
      msg: 'hugod crashed; scheduling restart with backoff',
      outcome: 'restarting',
    );
    _transition(
      SidecarState(
        status: SidecarStatus.restarting,
        restartAttempts: nextAttempt,
        lastError:
            'hugod exited unexpectedly (code $exitCode); retrying in ${backoff.inMilliseconds}ms.',
      ),
    );

    await _delay(backoff);
    if (_isStale(generation)) return _state;

    return _startInternal(
      generation: generation,
      restartAttempts: nextAttempt,
    );
  }

  void _startHealthMonitor({
    required int generation,
    required HugoEndpoint endpoint,
  }) {
    _healthMonitorTimer?.cancel();
    final interval = config.healthMonitorInterval;
    if (interval == null || interval <= Duration.zero) {
      return;
    }
    _healthMonitorTimer = Timer.periodic(interval, (_) async {
      if (_isStale(generation)) return;
      final probe = await _healthProbe.probe(
        endpoint,
        timeout: config.healthProbeTimeout,
      );
      if (_isStale(generation)) return;
      if (!probe.healthy) {
        if (_state.ownership == SidecarOwnership.attached) {
          _healthMonitorTimer?.cancel();
          _healthMonitorTimer = null;
          onEndpointChanged?.call(null);
          await _startInternal(generation: generation, restartAttempts: 0);
        }
        return;
      }
      final versionCheck = checkSidecarBuildInfo(
        appBuildInfo: buildInfo,
        daemonVersion: probe.version,
      );
      if (!versionCheck.isCompatible) {
        _healthMonitorTimer?.cancel();
        _healthMonitorTimer = null;
        final managed = _child;
        _child = null;
        if (managed != null) {
          await _terminateProcess(managed);
        }
        onEndpointChanged?.call(null);
        _transition(
          SidecarState(
            status: versionCheck.requiresUpdatePrompt
                ? SidecarStatus.versionMismatch
                : SidecarStatus.failed,
            daemonVersion: probe.version,
            versionCheck: versionCheck,
            updatePrompt: versionCheck.updatePrompt,
            lastError: versionCheck.reason,
          ),
        );
      }
    });
  }

  List<String> _buildServeArguments(HugoEndpoint localEndpoint) {
    final args = <String>[
      'serve',
      '--listen',
      config.listenAddr,
    ];
    final socketPath = localEndpoint.unixSocketPath;
    if (socketPath != null && socketPath.isNotEmpty) {
      args.addAll(<String>['--socket', socketPath]);
    }
    final dataDir = config.dataDir ??
        defaultHugoDataDir(env: _platform.environment);
    if (dataDir != null && dataDir.isNotEmpty) {
      args.addAll(<String>['--data-dir', dataDir]);
    }
    return args;
  }

  /// Stops supervision cleanly. Terminates a managed child process, or detaches
  /// without killing an externally installed `hugod` service.
  Future<void> stop() async {
    _stopping = true;
    _generation += 1;
    _healthMonitorTimer?.cancel();
    _healthMonitorTimer = null;

    final child = _child;
    _child = null;
    _childHealthySince = null;

    if (child != null) {
      await _terminateProcess(child);
    }
    onEndpointChanged?.call(null);
    if (!_disposed) {
      _transition(const SidecarState.stopped());
    }
    _log(
      level: 'info',
      msg: 'sidecar supervisor stopped',
      outcome: 'stopped',
    );
  }

  /// Disposes timers, child process, and stream resources.
  Future<void> dispose() async {
    if (_disposed) return;
    await stop();
    _disposed = true;
    await _stateController.close();
  }

  Future<void> _terminateProcess(SidecarProcessHandle child) async {
    child.kill(ProcessSignal.sigterm);
    try {
      await child.exitCode.timeout(config.shutdownTimeout);
    } on TimeoutException {
      child.kill(ProcessSignal.sigkill);
      try {
        await child.exitCode.timeout(const Duration(seconds: 1));
      } on TimeoutException {
        // Process ignored SIGKILL or fake handle never completes; move on.
      }
    }
  }

  bool _isStale(int generation) =>
      _disposed || _stopping || generation != _generation;

  SidecarState _transition(SidecarState next) {
    _state = next;
    if (!_disposed && !_stateController.isClosed) {
      _stateController.add(next);
    }
    return next;
  }

  void _log({
    required String level,
    required String msg,
    required String outcome,
  }) {
    _logger.emit(
      HugoDataLogRecord(
        ts: _clock().toUtc(),
        level: level,
        msg: msg,
        event: logEventName,
        service: HugoDataLogRecord.serviceName,
        version: buildInfo.version,
        commit: buildInfo.commit,
        traceId: _hexId(16),
        spanId: _hexId(8),
        accountId: '',
        botId: '',
        runId: '',
        outcome: outcome,
      ),
    );
  }

  String _hexId(int byteLength) {
    final buffer = StringBuffer();
    for (var i = 0; i < byteLength; i++) {
      buffer.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buffer.toString();
  }
}

// -----------------------------------------------------------------------------
// Riverpod Providers & Update Prompt Widget
// -----------------------------------------------------------------------------

final sidecarConfigProvider = Provider<SidecarConfig>(
  (ref) => const SidecarConfig(),
);

final sidecarSupervisorProvider = Provider<SidecarSupervisor>((ref) {
  var providerDisposed = false;
  final supervisor = SidecarSupervisor(
    buildInfo: ref.watch(buildInfoProvider),
    config: ref.watch(sidecarConfigProvider),
    logger: ref.watch(hugoDataLoggerProvider),
    onEndpointChanged: (HugoEndpoint? endpoint) {
      if (providerDisposed) return;
      final controller = ref.read(hugoEndpointProvider.notifier);
      if (endpoint != null) {
        controller.setEndpoint(endpoint);
      } else {
        controller.setEndpoint(HugoEndpoint.cloud());
      }
    },
  );
  ref.onDispose(() {
    providerDisposed = true;
    unawaited(supervisor.dispose());
  });
  return supervisor;
});

final sidecarStateProvider = StreamProvider<SidecarState>((ref) async* {
  final supervisor = ref.watch(sidecarSupervisorProvider);
  yield supervisor.state;
  yield* supervisor.states;
});

/// Banner displayed by the desktop app shell when a local `hugod` daemon is
/// detected with a different `Major.Minor.Rel` version line (AC-2).
class SidecarUpdateBanner extends StatelessWidget {
  const SidecarUpdateBanner({
    super.key,
    required this.state,
    this.onUpdate,
    this.onRetry,
  });

  final SidecarState state;
  final VoidCallback? onUpdate;
  final VoidCallback? onRetry;

  @override
  Widget build(BuildContext context) {
    if (!state.showsUpdatePrompt) {
      return const SizedBox.shrink();
    }
    final theme = Theme.of(context);
    return Material(
      key: const Key('sidecar-update-prompt'),
      color: theme.colorScheme.errorContainer,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
        child: Row(
          children: <Widget>[
            Expanded(
              child: Text(
                state.updatePrompt!,
                style: theme.textTheme.bodyMedium?.copyWith(
                  color: theme.colorScheme.onErrorContainer,
                ),
              ),
            ),
            if (onRetry != null) ...<Widget>[
              const SizedBox(width: 8),
              TextButton(
                key: const Key('sidecar-update-retry'),
                onPressed: onRetry,
                child: const Text('Retry'),
              ),
            ],
            if (onUpdate != null) ...<Widget>[
              const SizedBox(width: 8),
              FilledButton(
                key: const Key('sidecar-update-action'),
                onPressed: onUpdate,
                child: const Text('Update HUGO'),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
