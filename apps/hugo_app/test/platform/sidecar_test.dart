import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_app/data/api_provider.dart';
import 'package:hugo_app/data/logging.dart';
import 'package:hugo_app/platform/build_info.dart';
import 'package:hugo_app/platform/sidecar/sidecar.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path/path.dart' as p;

class _RealHttpOverrides extends HttpOverrides {}

class _FakeProcessHandle implements SidecarProcessHandle {
  _FakeProcessHandle(this.pid);

  @override
  final int pid;

  final Completer<int> _exitCompleter = Completer<int>();
  final List<ProcessSignal> receivedSignals = <ProcessSignal>[];
  bool get hasExited => _exitCompleter.isCompleted;

  @override
  Future<int> get exitCode => _exitCompleter.future;

  void crash([int code = 1]) {
    if (!_exitCompleter.isCompleted) {
      _exitCompleter.complete(code);
    }
  }

  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) {
    receivedSignals.add(signal);
    if (!_exitCompleter.isCompleted) {
      _exitCompleter.complete(0);
      return true;
    }
    return false;
  }
}

class _LaunchRecord {
  const _LaunchRecord({
    required this.executable,
    required this.arguments,
    required this.handle,
  });

  final String executable;
  final List<String> arguments;
  final _FakeProcessHandle handle;
}

class _FakeProcessRunner implements SidecarProcessRunner {
  _FakeProcessRunner({this.onStart});

  final Future<void> Function(_LaunchRecord record)? onStart;
  final List<_LaunchRecord> launches = <_LaunchRecord>[];
  int _nextPid = 4100;

  @override
  Future<SidecarProcessHandle> start(
    String executable,
    List<String> arguments, {
    Map<String, String>? environment,
  }) async {
    final handle = _FakeProcessHandle(_nextPid++);
    final record = _LaunchRecord(
      executable: executable,
      arguments: List<String>.unmodifiable(arguments),
      handle: handle,
    );
    launches.add(record);
    if (onStart != null) {
      await onStart!(record);
    }
    return handle;
  }
}

class _ScriptedHealthProbe implements SidecarHealthProbe {
  _ScriptedHealthProbe(this._handler);

  final FutureOr<SidecarHealthSnapshot> Function(
    HugoEndpoint endpoint,
    int callIndex,
  ) _handler;

  int callCount = 0;

  @override
  Future<SidecarHealthSnapshot> probe(
    HugoEndpoint endpoint, {
    Duration timeout = const Duration(milliseconds: 500),
  }) async {
    final index = callCount++;
    return await _handler(endpoint, index);
  }
}

/// Real local Unix-domain-socket HTTP server serving `/healthz` like `hugod`.
class _TestUnixHealthzServer {
  _TestUnixHealthzServer._(this.socketPath, this._server);

  final String socketPath;
  final HttpServer _server;

  static Future<_TestUnixHealthzServer> bind({
    required String socketPath,
    required String version,
    String commit = 'abcdef123',
    String service = 'hugod',
    String status = 'ok',
    String? headerVersionOverride,
  }) async {
    final serverSocket = await ServerSocket.bind(
      InternetAddress(socketPath, type: InternetAddressType.unix),
      0,
    );
    final httpServer = HttpServer.listenOn(serverSocket);
    httpServer.listen((HttpRequest request) async {
      if (request.uri.path == '/healthz') {
        request.response.statusCode = HttpStatus.ok;
        request.response.headers.contentType = ContentType.json;
        request.response.headers.set('Cache-Control', 'no-store');
        request.response.headers.set(
          'X-Hugo-Version',
          headerVersionOverride ?? version,
        );
        request.response.headers.set('X-Hugo-Commit', commit);
        request.response.write(
          jsonEncode(<String, Object?>{
            'status': status,
            'service': service,
            'version': version,
            'shortHash': commit,
          }),
        );
      } else {
        request.response.statusCode = HttpStatus.notFound;
      }
      await request.response.close();
    });
    return _TestUnixHealthzServer._(socketPath, httpServer);
  }

  Future<void> close() async {
    await _server.close(force: true);
    final sockFile = File(socketPath);
    if (sockFile.existsSync()) {
      sockFile.deleteSync();
    }
  }
}

class _SidecarShellHarness extends ConsumerStatefulWidget {
  const _SidecarShellHarness({
    required this.supervisor,
    this.onUpdateTapped,
  });

  final SidecarSupervisor supervisor;
  final VoidCallback? onUpdateTapped;

  @override
  ConsumerState<_SidecarShellHarness> createState() =>
      _SidecarShellHarnessState();
}

class _SidecarShellHarnessState extends ConsumerState<_SidecarShellHarness> {
  @override
  void initState() {
    super.initState();
    unawaited(widget.supervisor.start());
  }

  @override
  Widget build(BuildContext context) {
    final endpoint = ref.watch(hugoEndpointProvider);
    final stateAsync = ref.watch(sidecarStateProvider);
    final sidecarState = stateAsync.value ?? widget.supervisor.state;

    return MaterialApp(
      home: Scaffold(
        body: Column(
          children: <Widget>[
            SidecarUpdateBanner(
              state: sidecarState,
              onUpdate: widget.onUpdateTapped,
            ),
            Text(
              'sidecar:${sidecarState.status.name}',
              key: const Key('sidecar-status'),
            ),
            Text(
              'endpoint:${endpoint.mode.name}',
              key: const Key('active-endpoint-mode'),
            ),
          ],
        ),
      ),
    );
  }
}

void main() {
  final appBuildInfo = UiBuildInfo.resolve(
    version: '0.1.0.60.123456789',
    baseVersion: '0.1.0',
    build: '60',
    commit: '1234567890abcdef1234567890abcdef12345678',
    shortHash: '123456789',
    buildDate: '2026-12-12T12:00:00Z',
  );

  group('UIF-SIDECAR AC1: start bundled hugod and health-check over socket within 5s', () {
    test(
      'UIF-SIDECAR AC1: launches bundled hugod when no daemon is running and verifies /healthz over real Unix domain socket within 5s',
      () => HttpOverrides.runWithHttpOverrides(() async {
        final tempDir =
            await Directory.systemTemp.createTemp('hugo_sidecar_ac1_');
        _TestUnixHealthzServer? socketServer;
        addTearDown(() async {
          await socketServer?.close();
          if (tempDir.existsSync()) {
            tempDir.deleteSync(recursive: true);
          }
        });

        final socketPath = p.join(tempDir.path, 'hugod.sock');
        final logger = MemoryHugoDataLogger();
        final runner = _FakeProcessRunner(
          onStart: (_LaunchRecord record) async {
            // Simulate hugod binding its Unix socket shortly after process launch.
            socketServer = await _TestUnixHealthzServer.bind(
              socketPath: socketPath,
              version: '0.1.0.61.abcdef123',
            );
          },
        );

        final endpointEvents = <HugoEndpoint?>[];
        final supervisor = SidecarSupervisor(
          buildInfo: appBuildInfo,
          config: SidecarConfig(
            socketPath: socketPath,
            dataDir: tempDir.path,
            startupTimeout: const Duration(seconds: 5),
            healthPollInterval: const Duration(milliseconds: 20),
          ),
          platform: SidecarPlatformContext(
            operatingSystem: 'linux',
            resolvedExecutable: '/opt/hugo/hugo_app',
            currentDirectory: tempDir.path,
            environment: const <String, String>{},
          ),
          binaryLocator: () => '/opt/hugo/hugod',
          healthProbe: const DefaultSidecarHealthProbe(),
          processRunner: runner,
          logger: logger,
          onEndpointChanged: endpointEvents.add,
        );
        addTearDown(supervisor.dispose);

        final stopwatch = Stopwatch()..start();
        final state = await supervisor.start();
        stopwatch.stop();

        expect(stopwatch.elapsed, lessThan(const Duration(seconds: 5)));
        expect(runner.launches, hasLength(1));
        expect(runner.launches.single.executable, equals('/opt/hugo/hugod'));
        expect(
          runner.launches.single.arguments,
          containsAllInOrder(
            <String>['serve', '--listen', kDefaultHugodListenAddr],
          ),
        );
        expect(
          runner.launches.single.arguments,
          containsAllInOrder(<String>['--socket', socketPath]),
        );
        expect(
          runner.launches.single.arguments,
          containsAllInOrder(<String>['--data-dir', tempDir.path]),
        );

        expect(state.status, equals(SidecarStatus.running));
        expect(state.ownership, equals(SidecarOwnership.managed));
        expect(state.endpoint?.mode, equals(HugoEndpointMode.localSocket));
        expect(state.endpoint?.unixSocketPath, equals(socketPath));
        expect(state.daemonVersion, equals('0.1.0.61.abcdef123'));
        expect(endpointEvents.last?.mode, equals(HugoEndpointMode.localSocket));

        final runningLogs = logger.records
            .where(
              (r) =>
                  r.event == SidecarSupervisor.logEventName &&
                  r.outcome == 'running',
            )
            .toList();
        expect(runningLogs, isNotEmpty);
        expect(runningLogs.first.version, equals(appBuildInfo.version));
        expect(runningLogs.first.commit, equals(appBuildInfo.commit));
      }, _RealHttpOverrides()),
    );

    testWidgets(
      'UIF-SIDECAR AC1: when app shell loads with no daemon running, hugod starts and switches endpoint to localSocket within 5s',
      (WidgetTester tester) async {
        var daemonUp = false;
        final runner = _FakeProcessRunner(
          onStart: (_) async {
            daemonUp = true;
          },
        );
        final probe = _ScriptedHealthProbe((HugoEndpoint endpoint, int _) {
          if (!daemonUp) {
            return const SidecarHealthSnapshot.unhealthy('socket not present');
          }
          return SidecarHealthSnapshot(
            healthy: true,
            service: 'hugod',
            version: '0.1.0.61.abcdef123',
            commit: 'abcdef123',
            endpoint: endpoint,
          );
        });

        late SidecarSupervisor supervisor;
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(appBuildInfo),
              sidecarSupervisorProvider.overrideWith((ref) {
                var disposed = false;
                supervisor = SidecarSupervisor(
                  buildInfo: appBuildInfo,
                  config: const SidecarConfig(
                    socketPath: '/tmp/hugod-shell-ac1.sock',
                    startupTimeout: Duration(seconds: 5),
                  ),
                  platform: const SidecarPlatformContext(
                    operatingSystem: 'linux',
                    resolvedExecutable: '/opt/hugo/hugo_app',
                    currentDirectory: '/opt/hugo',
                    environment: <String, String>{},
                  ),
                  binaryLocator: () => '/opt/hugo/hugod',
                  healthProbe: probe,
                  processRunner: runner,
                  delay: (_) async {},
                  onEndpointChanged: (HugoEndpoint? endpoint) {
                    if (disposed) return;
                    ref.read(hugoEndpointProvider.notifier).setEndpoint(
                          endpoint ?? HugoEndpoint.cloud(),
                        );
                  },
                );
                ref.onDispose(() {
                  disposed = true;
                  unawaited(supervisor.dispose());
                });
                return supervisor;
              }),
            ],
            child: Consumer(
              builder: (BuildContext context, WidgetRef ref, _) {
                return _SidecarShellHarness(
                  supervisor: ref.watch(sidecarSupervisorProvider),
                );
              },
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(runner.launches, hasLength(1));
        expect(supervisor.state.status, equals(SidecarStatus.running));
        expect(find.text('sidecar:running'), findsOneWidget);
        expect(find.text('endpoint:localSocket'), findsOneWidget);
        expect(find.byKey(const Key('sidecar-update-prompt')), findsNothing);
      },
    );
  });

  group('UIF-SIDECAR AC2: refuse daemon of another minor version and show update prompt', () {
    test('UIF-SIDECAR AC2: version_check enforces exact first three version parts (Major.Minor.Rel)', () {
      // Same Major.Minor.Rel with different build and commit hash -> compatible.
      final sameLine = checkSidecarVersion(
        appVersion: '0.1.0.60.123456789',
        daemonVersion: '0.1.0.99.abcdef012',
      );
      expect(sameLine.isCompatible, isTrue);
      expect(sameLine.requiresUpdatePrompt, isFalse);

      // Different minor version -> refused with update prompt.
      final minorSkew = checkSidecarVersion(
        appVersion: '0.1.0.60.123456789',
        daemonVersion: '0.2.0.1.abcdef012',
      );
      expect(minorSkew.isCompatible, isFalse);
      expect(minorSkew.status, equals(SidecarVersionStatus.mismatch));
      expect(minorSkew.requiresUpdatePrompt, isTrue);
      expect(minorSkew.updatePrompt, contains('0.2.0.1.abcdef012'));
      expect(minorSkew.updatePrompt, contains('0.1.0.x'));

      // Different rel (3rd part) -> refused with update prompt.
      final relSkew = checkSidecarVersion(
        appVersion: '0.1.0.60.123456789',
        daemonVersion: '0.1.1.1.abcdef012',
      );
      expect(relSkew.isCompatible, isFalse);
      expect(relSkew.status, equals(SidecarVersionStatus.mismatch));
      expect(relSkew.requiresUpdatePrompt, isTrue);

      // Different major version -> refused with update prompt.
      final majorSkew = checkSidecarVersion(
        appVersion: '0.1.0.60.123456789',
        daemonVersion: '1.1.0.1.abcdef012',
      );
      expect(majorSkew.isCompatible, isFalse);
      expect(majorSkew.status, equals(SidecarVersionStatus.mismatch));

      // Missing / malformed / header-body conflicting daemon version -> refused.
      expect(
        checkSidecarVersion(
          appVersion: '0.1.0.60.123456789',
          daemonVersion: 'dev',
        ).status,
        equals(SidecarVersionStatus.invalidDaemonVersion),
      );
      expect(
        extractDaemonVersion(
          headerVersion: '0.1.0.60.123456789',
          bodyVersion: '0.2.0.60.123456789',
        ),
        isNull,
      );
      expect(
        extractDaemonVersion(
          headerVersion: '0.1.0.60.123456789',
          bodyVersion: '0.1.0.60.123456789',
        ),
        equals('0.1.0.60.123456789'),
      );
    });

    testWidgets(
      'UIF-SIDECAR AC2: when a daemon of another minor version is detected, app shows update prompt and does not use it',
      (WidgetTester tester) async {
        final logger = MemoryHugoDataLogger();
        final runner = _FakeProcessRunner();
        final probe = _ScriptedHealthProbe((HugoEndpoint endpoint, int _) {
          return SidecarHealthSnapshot(
            healthy: true,
            service: 'hugod',
            version: '0.2.0.12.deadbeef0',
            commit: 'deadbeef0',
            endpoint: endpoint,
          );
        });

        var updateTapped = false;
        late SidecarSupervisor supervisor;

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              buildInfoProvider.overrideWithValue(appBuildInfo),
              hugoDataLoggerProvider.overrideWithValue(logger),
              sidecarSupervisorProvider.overrideWith((ref) {
                var disposed = false;
                supervisor = SidecarSupervisor(
                  buildInfo: appBuildInfo,
                  config: const SidecarConfig(
                    socketPath: '/tmp/hugod-mismatch.sock',
                  ),
                  platform: const SidecarPlatformContext(
                    operatingSystem: 'linux',
                    resolvedExecutable: '/opt/hugo/hugo_app',
                    currentDirectory: '/opt/hugo',
                    environment: <String, String>{},
                  ),
                  binaryLocator: () => '/opt/hugo/hugod',
                  healthProbe: probe,
                  processRunner: runner,
                  logger: logger,
                  delay: (_) async {},
                  onEndpointChanged: (HugoEndpoint? endpoint) {
                    if (disposed) return;
                    ref.read(hugoEndpointProvider.notifier).setEndpoint(
                          endpoint ?? HugoEndpoint.cloud(),
                        );
                  },
                );
                ref.onDispose(() {
                  disposed = true;
                  unawaited(supervisor.dispose());
                });
                return supervisor;
              }),
            ],
            child: Consumer(
              builder: (BuildContext context, WidgetRef ref, _) {
                return _SidecarShellHarness(
                  supervisor: ref.watch(sidecarSupervisorProvider),
                  onUpdateTapped: () => updateTapped = true,
                );
              },
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(supervisor.state.status, equals(SidecarStatus.versionMismatch));
        expect(supervisor.state.isUsable, isFalse);
        expect(supervisor.state.endpoint, isNull);
        expect(supervisor.state.showsUpdatePrompt, isTrue);
        // Must not spawn a conflicting second daemon over the existing socket.
        expect(runner.launches, isEmpty);
        // Must remain on cloud fallback and NEVER route API traffic to mismatched daemon.
        expect(find.text('endpoint:cloud'), findsOneWidget);
        expect(find.text('sidecar:versionMismatch'), findsOneWidget);
        expect(find.byKey(const Key('sidecar-update-prompt')), findsOneWidget);
        expect(find.textContaining('0.2.0.12.deadbeef0'), findsOneWidget);

        await tester.tap(find.byKey(const Key('sidecar-update-action')));
        expect(updateTapped, isTrue);

        // Also verify a freshly spawned mismatched binary is killed and refused.
        final spawnedRunner = _FakeProcessRunner();
        var spawnedProbeCalls = 0;
        final spawnedSupervisor = SidecarSupervisor(
          buildInfo: appBuildInfo,
          config: const SidecarConfig(socketPath: '/tmp/hugod-spawn-mismatch.sock'),
          platform: const SidecarPlatformContext(
            operatingSystem: 'linux',
            resolvedExecutable: '/opt/hugo/hugo_app',
            currentDirectory: '/opt/hugo',
            environment: <String, String>{},
          ),
          binaryLocator: () => '/opt/hugo/hugod',
          healthProbe: _ScriptedHealthProbe((HugoEndpoint endpoint, int _) {
            spawnedProbeCalls++;
            if (spawnedProbeCalls == 1) {
              return const SidecarHealthSnapshot.unhealthy('not running');
            }
            return SidecarHealthSnapshot(
              healthy: true,
              service: 'hugod',
              version: '0.3.0.1.999999999',
              commit: '999999999',
              endpoint: endpoint,
            );
          }),
          processRunner: spawnedRunner,
          delay: (_) async {},
        );
        addTearDown(spawnedSupervisor.dispose);

        final res = await spawnedSupervisor.start();
        expect(res.status, equals(SidecarStatus.versionMismatch));
        expect(res.endpoint, isNull);
        expect(spawnedRunner.launches, hasLength(1));
        expect(spawnedRunner.launches.single.handle.hasExited, isTrue);
        expect(
          spawnedRunner.launches.single.handle.receivedSignals,
          contains(ProcessSignal.sigterm),
        );
      },
    );
  });

  group('UIF-SIDECAR AC3: attach, crash & backoff restart, and platform binary locator', () {
    test(
      'UIF-SIDECAR AC3: attaches to already-running compatible service without spawning or killing it on stop',
      () async {
        final runner = _FakeProcessRunner();
        final endpointEvents = <HugoEndpoint?>[];
        final supervisor = SidecarSupervisor(
          buildInfo: appBuildInfo,
          config: const SidecarConfig(socketPath: '/tmp/hugod-service.sock'),
          platform: const SidecarPlatformContext(
            operatingSystem: 'macos',
            resolvedExecutable: '/Applications/HUGO.app/Contents/MacOS/hugo_app',
            currentDirectory: '/tmp',
            environment: <String, String>{},
          ),
          binaryLocator: () => '/Applications/HUGO.app/Contents/Helpers/hugod',
          healthProbe: _ScriptedHealthProbe((HugoEndpoint endpoint, int _) {
            return SidecarHealthSnapshot(
              healthy: true,
              service: 'hugod',
              version: '0.1.0.58.777777777',
              commit: '777777777',
              endpoint: endpoint,
            );
          }),
          processRunner: runner,
          onEndpointChanged: endpointEvents.add,
          delay: (_) async {},
        );
        addTearDown(supervisor.dispose);

        final state = await supervisor.start();
        expect(state.status, equals(SidecarStatus.attached));
        expect(state.ownership, equals(SidecarOwnership.attached));
        expect(state.isUsable, isTrue);
        expect(state.endpoint?.unixSocketPath, equals('/tmp/hugod-service.sock'));
        expect(runner.launches, isEmpty);
        expect(endpointEvents.last?.mode, equals(HugoEndpointMode.localSocket));

        await supervisor.stop();
        expect(supervisor.state.status, equals(SidecarStatus.stopped));
        expect(runner.launches, isEmpty);
        expect(endpointEvents.last, isNull);
      },
    );

    test(
      'UIF-SIDECAR AC3: restarts crashed child with capped exponential backoff and fails after max attempts',
      () async {
        final recordedDelays = <Duration>[];
        final endpointEvents = <HugoEndpoint?>[];
        var runningInstance = false;

        final probe = _ScriptedHealthProbe((HugoEndpoint endpoint, int _) {
          if (!runningInstance) {
            return const SidecarHealthSnapshot.unhealthy('down');
          }
          return SidecarHealthSnapshot(
            healthy: true,
            service: 'hugod',
            version: '0.1.0.60.123456789',
            commit: '123456789',
            endpoint: endpoint,
          );
        });

        final hookedRunner = _FakeProcessRunner(
          onStart: (_LaunchRecord record) async {
            runningInstance = true;
          },
        );

        var now = DateTime.utc(2026, 12, 12, 12, 0, 0);
        final supervisor = SidecarSupervisor(
          buildInfo: appBuildInfo,
          config: const SidecarConfig(
            socketPath: '/tmp/hugod-restart.sock',
            initialBackoff: Duration(milliseconds: 250),
            maxBackoff: Duration(milliseconds: 1000),
            maxRestartAttempts: 3,
            stableRunResetDuration: Duration(seconds: 30),
          ),
          platform: const SidecarPlatformContext(
            operatingSystem: 'linux',
            resolvedExecutable: '/opt/hugo/hugo_app',
            currentDirectory: '/opt/hugo',
            environment: <String, String>{},
          ),
          binaryLocator: () => '/opt/hugo/hugod',
          healthProbe: probe,
          processRunner: hookedRunner,
          onEndpointChanged: endpointEvents.add,
          clock: () => now,
          delay: (Duration d) async {
            recordedDelays.add(d);
            now = now.add(d);
          },
        );
        addTearDown(supervisor.dispose);

        // Initial healthy start.
        final initial = await supervisor.start();
        expect(initial.status, equals(SidecarStatus.running));
        expect(hookedRunner.launches, hasLength(1));

        // Crash 1 -> backoff 250ms -> recovers on launch 2.
        final recovered1 = supervisor.states.firstWhere(
          (s) => s.status == SidecarStatus.running && s.restartAttempts == 1,
        );
        runningInstance = false;
        hookedRunner.launches[0].handle.crash(137);
        await recovered1;
        expect(hookedRunner.launches, hasLength(2));
        expect(recordedDelays, equals(<Duration>[const Duration(milliseconds: 250)]));

        // Crash 2 (quickly, < stableRunResetDuration) -> backoff 500ms -> recovers on launch 3.
        final recovered2 = supervisor.states.firstWhere(
          (s) => s.status == SidecarStatus.running && s.restartAttempts == 2,
        );
        runningInstance = false;
        hookedRunner.launches[1].handle.crash(139);
        await recovered2;
        expect(hookedRunner.launches, hasLength(3));
        expect(
          recordedDelays,
          equals(<Duration>[
            const Duration(milliseconds: 250),
            const Duration(milliseconds: 500),
          ]),
        );

        // Crash 3 -> backoff 1000ms -> recovers on launch 4.
        final recovered3 = supervisor.states.firstWhere(
          (s) => s.status == SidecarStatus.running && s.restartAttempts == 3,
        );
        runningInstance = false;
        hookedRunner.launches[2].handle.crash(1);
        await recovered3;
        expect(hookedRunner.launches, hasLength(4));
        expect(
          recordedDelays,
          equals(<Duration>[
            const Duration(milliseconds: 250),
            const Duration(milliseconds: 500),
            const Duration(milliseconds: 1000),
          ]),
        );

        // Crash 4 exceeds maxRestartAttempts (3) -> fails cleanly without looping.
        final failedFuture = supervisor.states.firstWhere(
          (s) => s.status == SidecarStatus.failed,
        );
        runningInstance = false;
        hookedRunner.launches[3].handle.crash(1);
        final failed = await failedFuture;
        expect(failed.status, equals(SidecarStatus.failed));
        expect(failed.endpoint, isNull);
        expect(endpointEvents.last, isNull);
      },
    );

    test(
      'UIF-SIDECAR AC3: locates bundled hugod across macOS, Linux, Windows and handles missing binary',
      () async {
        // macOS bundle helper path
        final macPath = locateBundledHugod(
          platform: const SidecarPlatformContext(
            operatingSystem: 'macos',
            resolvedExecutable: '/Applications/HUGO.app/Contents/MacOS/hugo_app',
            currentDirectory: '/Users/alice',
            environment: <String, String>{},
          ),
          fileExists: (String path) =>
              path == '/Applications/HUGO.app/Contents/Helpers/hugod',
        );
        expect(macPath, equals('/Applications/HUGO.app/Contents/Helpers/hugod'));

        // Linux deb package path
        final linuxPath = locateBundledHugod(
          platform: const SidecarPlatformContext(
            operatingSystem: 'linux',
            resolvedExecutable: '/usr/bin/hugo-app',
            currentDirectory: '/home/alice',
            environment: <String, String>{},
          ),
          fileExists: (String path) => path == '/usr/lib/hugo/hugod',
        );
        expect(linuxPath, equals('/usr/lib/hugo/hugod'));

        // Windows side-by-side exe path
        final windowsPath = locateBundledHugod(
          platform: const SidecarPlatformContext(
            operatingSystem: 'windows',
            resolvedExecutable: r'C:\Program Files\HUGO\hugo_app.exe',
            currentDirectory: r'C:\Users\alice',
            environment: <String, String>{},
          ),
          fileExists: (String path) =>
              path == r'C:\Program Files\HUGO\hugod.exe',
        );
        expect(windowsPath, equals(r'C:\Program Files\HUGO\hugod.exe'));

        // HUGOD_BIN override takes precedence
        final overridePath = locateBundledHugod(
          platform: const SidecarPlatformContext(
            operatingSystem: 'linux',
            resolvedExecutable: '/usr/bin/hugo-app',
            currentDirectory: '/home/alice',
            environment: <String, String>{'HUGOD_BIN': '/custom/bin/hugod'},
          ),
          fileExists: (String path) => path == '/custom/bin/hugod',
        );
        expect(overridePath, equals('/custom/bin/hugod'));

        // Missing binary fails supervisor cleanly without throwing.
        final supervisor = SidecarSupervisor(
          buildInfo: appBuildInfo,
          config: const SidecarConfig(socketPath: '/tmp/hugod-missing.sock'),
          platform: const SidecarPlatformContext(
            operatingSystem: 'linux',
            resolvedExecutable: '/opt/hugo/hugo_app',
            currentDirectory: '/opt/hugo',
            environment: <String, String>{},
          ),
          binaryLocator: () => null,
          healthProbe: _ScriptedHealthProbe(
            (_, _) => const SidecarHealthSnapshot.unhealthy('down'),
          ),
          delay: (_) async {},
        );
        addTearDown(supervisor.dispose);

        final missingState = await supervisor.start();
        expect(missingState.status, equals(SidecarStatus.failed));
        expect(missingState.lastError, contains('not found'));
      },
    );
  });
}
