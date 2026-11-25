import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:mce4d_dart_provider/resolve.dart';
import 'package:path/path.dart' as p;

const _maxCaptureBytes = 16 << 20;
const _maxPendingFacts = 120000;
const _provider = 'mce4d-dart';

String _digest(Object? value) =>
    sha256.convert(utf8.encode(jsonEncode(value))).toString();

Future<void> main(List<String> args) async {
  if (args.length != 1)
    throw const FormatException('Expected approved SDK directory');
  final request = await _readStart();
  final profile = request['profile'] as Map<String, dynamic>;
  if (request['type'] != 'analyze_start' ||
      request['provider_protocol'] != 1 ||
      request['provider_id'] != _provider ||
      profile['language'] != 'dart' ||
      File(p.join(args.single, 'version')).readAsStringSync().trim() !=
          profile['sdk_version']) {
    throw const FormatException('Wrong provider identity');
  }
  final root = request['snapshot_root'] as String;
  final manifestPath = request['manifest_path'] as String;
  if (p.dirname(manifestPath) != root)
    throw const FormatException('Manifest outside capture');
  final material = File(manifestPath).readAsBytesSync();
  if (material.length > 1 << 20 ||
      sha256.convert(material).toString() != request['manifest_digest']) {
    throw const FormatException('Wrong manifest bytes');
  }
  final manifest = jsonDecode(utf8.decode(material)) as Map<String, dynamic>;
  final profilePackages = profile['packages'] as List<dynamic>;
  final packages = <String, (String, String)>{
    for (final item in profilePackages)
      item['name'] as String: (
        item['library_root'] as String,
        item['language_version'] as String,
      ),
  };
  final files = <String, String>{};
  var size = 0;
  var excluded = 0;
  for (final item in manifest['files'] as List<dynamic>) {
    final name = item['path'] as String;
    if (!name.endsWith('.dart') ||
        !packages.values.any((pkg) => name.startsWith('${pkg.$1}/')))
      continue;
    if (item['status'] != 'captured') {
      excluded++;
      continue;
    }
    if (name
        .split('/')
        .any(
          (part) =>
              part.isEmpty ||
              part == '.' ||
              part == '..' ||
              part.contains('\\') ||
              part.contains(':'),
        )) {
      throw const FormatException('Invalid capture member');
    }
    final expected = item['byte_length'] as int;
    if (expected < 0 || expected > _maxCaptureBytes - size) {
      throw const FormatException('Dart capture exceeds worker budget');
    }
    final bytes = File(p.joinAll([root, ...name.split('/')])).readAsBytesSync();
    if (bytes.length != expected ||
        sha256.convert(bytes).toString() != item['content_hash']) {
      throw const FormatException('Wrong captured source bytes');
    }
    size += expected;
    var body = utf8.decode(bytes);
    if (bytes.length >= 3 &&
        bytes[0] == 0xef &&
        bytes[1] == 0xbb &&
        bytes[2] == 0xbf) {
      body = '\ufeff$body';
    }
    files[name] = body;
  }
  final stream = _Frames(request);
  final snapshot = manifest['snapshot_digest'] as String;
  final packageKeys = {
    for (final name in packages.keys)
      name: _digest(['dart-package', name, packages[name]!.$1]),
  };
  final packageByFile = <String, String>{};
  for (final name in packageKeys.keys.toList()..sort()) {
    final key = packageKeys[name]!;
    stream.add('packages', {
      'package_key': key,
      'import_path': 'package:$name',
      'module_key': key,
      'variant': 'production',
      'input_digest': snapshot,
      'semantic_status': 'partial',
    });
    for (final file in files.keys.where(
      (file) => file.startsWith('${packages[name]!.$1}/'),
    )) {
      packageByFile[file] = key;
    }
  }
  final fileIds = {
    for (final file in files.keys) file: _digest(['dart-file', file]),
  };
  for (final file in fileIds.keys.toList()..sort()) {
    final id = fileIds[file]!;
    stream.add(
      'symbols',
      _symbol(
        id,
        file,
        packageByFile[file]!,
        id,
        'file',
        p.posix.basename(file),
        '',
        false,
        0,
        utf8.encode(files[file]!).length,
      ),
    );
  }
  final declarations = <(String, int), String>{};
  final pending = <Map<String, Object?>>[];
  var diagnostics = 0;
  var missingImports = 0;
  final emittedDiagnostics = <String>{};
  await for (final fact in resolveDart(args.single, files, packages)) {
    final type = fact['type'] as String;
    final file = fact['path'] as String;
    final start = fact['start_byte'] as int;
    final end = fact['end_byte'] as int;
    if (type == 'diagnostic') {
      final code = (fact['code'] as String).toUpperCase();
      final id = _digest(['dart-diagnostic', file, code, start, end]);
      if (!emittedDiagnostics.add(id)) continue;
      diagnostics++;
      if (code == 'URI_DOES_NOT_EXIST') missingImports++;
      stream.add('diagnostics', {
        'diagnostic_id': id,
        'path': file,
        'package_key': packageByFile[file],
        'code': code,
        'severity': 'info',
        'message': 'Dart analyzer reported $code.',
        'scope_description': 'Selected captured Dart package roots.',
      });
    } else if (type == 'definition') {
      final name = fact['name'] as String;
      final anchor = (fact['target'] as String, fact['target_utf16'] as int);
      if (anchor.$1 != file || declarations.containsKey(anchor)) continue;
      final id = _digest(['dart-symbol', file, start, end, name]);
      declarations[anchor] = id;
      final kind = _kind(fact['kind'] as String);
      stream.add(
        'symbols',
        _symbol(
          id,
          file,
          packageByFile[file]!,
          fileIds[file]!,
          kind,
          name,
          fact['signature'] as String,
          !name.startsWith('_'),
          start,
          end,
        ),
      );
    } else if (fact['target'] != null && fact['selected'] != false) {
      pending.add(fact);
    }
    if (pending.length + declarations.length + emittedDiagnostics.length >
        _maxPendingFacts) {
      throw const FormatException('Dart fact budget exceeded');
    }
  }
  final emitted = <String>{};
  for (final fact in pending) {
    final file = fact['path'] as String;
    final target = fact['target'] as String;
    final type = fact['type'] as String;
    final start = fact['start_byte'] as int;
    final end = fact['end_byte'] as int;
    final targetId = switch (type) {
      'reference' => declarations[(target, fact['target_utf16'] as int)],
      _ => fileIds[target],
    };
    if (targetId == null) continue;
    final id = _digest(['dart-relation', file, start, end, type, targetId]);
    if (!emitted.add(id)) continue;
    stream.add('relations', {
      'relation_id': id,
      'source_symbol_id': fileIds[file],
      'target_symbol_id': targetId,
      'kind': type == 'reference' ? 'REFERS_TO' : 'IMPORTS',
      'evidence_kind': 'type_resolved',
      'site_path': file,
      'range': _range(start, end),
      'reason': type,
      'unresolved_label': null,
    });
  }
  stream.finish(snapshot, [
    _gap(
      'GRAPH_COVERAGE_PARTIAL',
      'Dart facts cover static names inside the selected captured library roots.',
    ),
    if (files.isEmpty)
      _gap(
        'DART_CAPTURE_EMPTY',
        'No admitted Dart source in the configured library roots.',
      ),
    if (excluded > 0)
      _gap(
        'DART_SOURCE_EXCLUDED',
        'Some Dart source was outside content admission.',
        excluded,
      ),
    if (diagnostics > 0)
      _gap(
        'DART_ANALYZER_DIAGNOSTICS',
        'Some units have analyzer diagnostics.',
        diagnostics,
      ),
    if (missingImports > 0)
      _gap(
        'DART_DEPENDENCY_UNRESOLVED',
        'Some imports or generated inputs could not be resolved from the captured closure.',
        missingImports,
      ),
  ]);
  await stdout.flush();
}

Map<String, Object?> _gap(String code, String reason, [int? count]) => {
  'code': code,
  'reason': reason,
  'count': count,
  'source_refs': [],
};

Map<String, int> _range(int start, int end) => {
  'start_byte': start,
  'end_byte': end,
};

String _kind(String analyzerKind) => switch (analyzerKind.toUpperCase()) {
  'FUNCTION' => 'function',
  'METHOD' || 'CONSTRUCTOR' || 'GETTER' || 'SETTER' => 'method',
  'CLASS' ||
  'ENUM' ||
  'MIXIN' ||
  'EXTENSION' ||
  'EXTENSION_TYPE' ||
  'TYPE_ALIAS' ||
  'TYPE_PARAMETER' => 'type',
  'FIELD' => 'field',
  'PARAMETER' => 'parameter',
  _ => 'variable',
};

Map<String, Object?> _symbol(
  String id,
  String file,
  String package,
  String scope,
  String kind,
  String name,
  String signature,
  bool exported,
  int start,
  int end,
) {
  String bounded(String value, int max) =>
      String.fromCharCodes(value.runes.take(max));
  return {
    'symbol_id': id,
    'path': file,
    'package_key': package,
    'kind': kind,
    'name': bounded(name, 512),
    'qualified_name': bounded('$file:$name', 2048),
    'scope_key': scope,
    'range': _range(start, end),
    'signature': bounded(signature, 8192),
    'exported': exported,
  };
}

Future<Map<String, dynamic>> _readStart() async {
  final bytes = <int>[];
  await for (final chunk in stdin) {
    if (bytes.length + chunk.length > (64 << 10) + 40) {
      throw const FormatException('Oversize provider start');
    }
    bytes.addAll(chunk);
  }
  final wire = utf8.decode(bytes);
  final split = wire.indexOf('\r\n\r\n');
  if (split < 0) throw const FormatException('Missing provider header');
  final header = RegExp(r'^Content-Length: ([0-9]+)$')
      .firstMatch(wire.substring(0, split));
  final body = wire.substring(split + 4);
  if (header == null || int.parse(header[1]!) != utf8.encode(body).length) {
    throw const FormatException('Wrong provider frame length');
  }
  return jsonDecode(body) as Map<String, dynamic>;
}

class _Frames {
  final Map<String, dynamic> request;
  int sequence = 1;
  int _items = 0;
  final _facts = <String, List<Map<String, Object?>>>{
    'packages': [],
    'symbols': [],
    'relations': [],
    'diagnostics': [],
  };

  _Frames(this.request);

  void add(String type, Map<String, Object?> fact) {
    _facts[type]!.add(fact);
    if (++_items >= 20) _flush();
  }

  void _send(Map<String, Object?> body) {
    final data = utf8.encode(
      jsonEncode({
        'provider_protocol': 1,
        'job_id': request['job_id'],
        'sequence': sequence++,
        ...body,
      }),
    );
    if (data.length > (request['max_frame_bytes'] as int)) {
      throw const FormatException('Oversize provider fact frame');
    }
    stdout.add(ascii.encode('Content-Length: ${data.length}\r\n\r\n'));
    stdout.add(data);
  }

  void _flush() {
    if (_items == 0) return;
    _send({'type': 'analyze_batch', ..._facts});
    for (final facts in _facts.values) {
      facts.clear();
    }
    _items = 0;
  }

  void finish(String snapshot, List<Map<String, Object?>> gaps) {
    _flush();
    _send({
      'type': 'analyze_done',
      'status': 'partial',
      'input_digest': snapshot,
      'capabilities': [
        {
          'name': 'dart_semantics',
          'provider_id': _provider,
          'provider_version': 'analyzer-10.2.0',
          'status': 'partial',
        },
      ],
      'gaps': gaps,
      'error': null,
    });
  }
}
