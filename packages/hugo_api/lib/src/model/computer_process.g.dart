// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer_process.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerProcessCWProxy {
  ComputerProcess pid(int pid);

  ComputerProcess ppid(int? ppid);

  ComputerProcess user(String user);

  ComputerProcess state(String? state);

  ComputerProcess cpuPercent(double? cpuPercent);

  ComputerProcess rssBytes(int? rssBytes);

  ComputerProcess command(String command);

  ComputerProcess startedAt(DateTime? startedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerProcess(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerProcess(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerProcess call({
    int pid,
    int? ppid,
    String user,
    String? state,
    double? cpuPercent,
    int? rssBytes,
    String command,
    DateTime? startedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputerProcess.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputerProcess.copyWith.fieldName(...)`
class _$ComputerProcessCWProxyImpl implements _$ComputerProcessCWProxy {
  const _$ComputerProcessCWProxyImpl(this._value);

  final ComputerProcess _value;

  @override
  ComputerProcess pid(int pid) => this(pid: pid);

  @override
  ComputerProcess ppid(int? ppid) => this(ppid: ppid);

  @override
  ComputerProcess user(String user) => this(user: user);

  @override
  ComputerProcess state(String? state) => this(state: state);

  @override
  ComputerProcess cpuPercent(double? cpuPercent) =>
      this(cpuPercent: cpuPercent);

  @override
  ComputerProcess rssBytes(int? rssBytes) => this(rssBytes: rssBytes);

  @override
  ComputerProcess command(String command) => this(command: command);

  @override
  ComputerProcess startedAt(DateTime? startedAt) => this(startedAt: startedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerProcess(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerProcess(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerProcess call({
    Object? pid = const $CopyWithPlaceholder(),
    Object? ppid = const $CopyWithPlaceholder(),
    Object? user = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
    Object? cpuPercent = const $CopyWithPlaceholder(),
    Object? rssBytes = const $CopyWithPlaceholder(),
    Object? command = const $CopyWithPlaceholder(),
    Object? startedAt = const $CopyWithPlaceholder(),
  }) {
    return ComputerProcess(
      pid: pid == const $CopyWithPlaceholder()
          ? _value.pid
          // ignore: cast_nullable_to_non_nullable
          : pid as int,
      ppid: ppid == const $CopyWithPlaceholder()
          ? _value.ppid
          // ignore: cast_nullable_to_non_nullable
          : ppid as int?,
      user: user == const $CopyWithPlaceholder()
          ? _value.user
          // ignore: cast_nullable_to_non_nullable
          : user as String,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as String?,
      cpuPercent: cpuPercent == const $CopyWithPlaceholder()
          ? _value.cpuPercent
          // ignore: cast_nullable_to_non_nullable
          : cpuPercent as double?,
      rssBytes: rssBytes == const $CopyWithPlaceholder()
          ? _value.rssBytes
          // ignore: cast_nullable_to_non_nullable
          : rssBytes as int?,
      command: command == const $CopyWithPlaceholder()
          ? _value.command
          // ignore: cast_nullable_to_non_nullable
          : command as String,
      startedAt: startedAt == const $CopyWithPlaceholder()
          ? _value.startedAt
          // ignore: cast_nullable_to_non_nullable
          : startedAt as DateTime?,
    );
  }
}

extension $ComputerProcessCopyWith on ComputerProcess {
  /// Returns a callable class that can be used as follows: `instanceOfComputerProcess.copyWith(...)` or like so:`instanceOfComputerProcess.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerProcessCWProxy get copyWith => _$ComputerProcessCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ComputerProcess _$ComputerProcessFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ComputerProcess',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['pid', 'user', 'command']);
        final val = ComputerProcess(
          pid: $checkedConvert('pid', (v) => (v as num).toInt()),
          ppid: $checkedConvert('ppid', (v) => (v as num?)?.toInt()),
          user: $checkedConvert('user', (v) => v as String),
          state: $checkedConvert('state', (v) => v as String?),
          cpuPercent: $checkedConvert(
            'cpu_percent',
            (v) => (v as num?)?.toDouble(),
          ),
          rssBytes: $checkedConvert('rss_bytes', (v) => (v as num?)?.toInt()),
          command: $checkedConvert('command', (v) => v as String),
          startedAt: $checkedConvert(
            'started_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'cpuPercent': 'cpu_percent',
        'rssBytes': 'rss_bytes',
        'startedAt': 'started_at',
      },
    );

Map<String, dynamic> _$ComputerProcessToJson(ComputerProcess instance) =>
    <String, dynamic>{
      'pid': instance.pid,
      'ppid': ?instance.ppid,
      'user': instance.user,
      'state': ?instance.state,
      'cpu_percent': ?instance.cpuPercent,
      'rss_bytes': ?instance.rssBytes,
      'command': instance.command,
      'started_at': ?instance.startedAt?.toIso8601String(),
    };
