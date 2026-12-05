import 'dart:convert';
import 'dart:io';

import 'package:mce4d_dart_provider/resolve.dart';

Future<void> main() async {
  final files = {
    'client/lib/client.dart': '''
import 'package:common/api.dart' as api;
import 'local.dart';
import 'default.dart' if (dart.library.io) 'native.dart' as platform;
import 'package:missing/generated.dart';
// Tiếng Việt 😀
int consume() => api.value(3) + value(5) + platform.selected();
''',
    'client/lib/local.dart': 'int value(int x) => x * 2;',
    'client/lib/default.dart': 'int selected() => 1;',
    'client/lib/native.dart': 'int selected() => 2;',
    'common/lib/api.dart': "export 'implementation.dart' show value;",
    'common/lib/implementation.dart': '''
import 'cycle.dart';
part 'part.dart';
int value(int x) => fromPart() + x;
''',
    'common/lib/cycle.dart': '''
import 'implementation.dart';
int fromCycle() => value(2);
''',
    'common/lib/part.dart': '''
part of 'implementation.dart';
int fromPart() => fromCycle();
''',
  };
  final packages = {
    'client': ('client/lib', '3.9'),
    'common': ('common/lib', '3.9'),
  };
  final sdk = File(Platform.resolvedExecutable).parent.parent.path;
  Future<List<Map<String, Object?>>> run(Map<String, String> input) async =>
      (await resolveDart(sdk, input, packages).toList());
  final facts = await run(files);
  bool fact(String type, String path, String value, String target) {
    final bytes = utf8.encode(files[path]!);
    return facts.any(
      (f) =>
          f['type'] == type &&
          f['path'] == path &&
          f['target'] == target &&
          utf8.decode(
                bytes.sublist(f['start_byte'] as int, f['end_byte'] as int),
              ) ==
              value,
    );
  }

  void check(bool value, String description) {
    if (!value) throw StateError(description);
  }

  check(
    fact(
      'reference',
      'client/lib/client.dart',
      'value',
      'common/lib/implementation.dart',
    ),
    'prefixed cross-package target',
  );
  check(
    fact(
      'reference',
      'client/lib/client.dart',
      'value',
      'client/lib/local.dart',
    ),
    'identical name resolves to local declaration',
  );
  check(
    fact(
      'definition',
      'common/lib/implementation.dart',
      'value',
      'common/lib/implementation.dart',
    ),
    'definition spans the declared name',
  );
  check(
    fact(
      'import',
      'client/lib/client.dart',
      "'package:common/api.dart'",
      'common/lib/api.dart',
    ),
    'package import',
  );
  check(
    fact(
      'export',
      'common/lib/api.dart',
      "'implementation.dart'",
      'common/lib/implementation.dart',
    ),
    'export edge',
  );
  check(
    fact(
      'part',
      'common/lib/implementation.dart',
      "'part.dart'",
      'common/lib/part.dart',
    ),
    'part edge',
  );
  check(
    fact(
      'reference',
      'common/lib/part.dart',
      'fromCycle',
      'common/lib/cycle.dart',
    ),
    'part resolves in its containing library',
  );
  check(
    fact(
      'reference',
      'common/lib/cycle.dart',
      'value',
      'common/lib/implementation.dart',
    ),
    'cyclic import resolves',
  );
  final conditional = facts.singleWhere(
    (f) =>
        f['path'] == 'client/lib/client.dart' &&
        f['type'] == 'conditional_import',
  );
  check(conditional['target'] == 'client/lib/native.dart', 'conditional URI');
  final selected = conditional['selected'] == true
      ? 'client/lib/native.dart'
      : 'client/lib/default.dart';
  check(
    fact('reference', 'client/lib/client.dart', 'selected', selected),
    'binding follows the analyzer-selected conditional implementation',
  );
  check(
    facts.any(
      (f) =>
          f['type'] == 'diagnostic' &&
          f['path'] == 'client/lib/client.dart' &&
          (f['code'] as String).toLowerCase().contains('uri_does_not_exist'),
    ),
    'missing generated dependency has a gap',
  );

  final changed = {
    ...files,
    'common/lib/implementation.dart': '''
import 'cycle.dart';
part 'part.dart';
int replacement(String x) => fromPart() + x.length;
''',
  };
  final rebuilt = await run(changed);
  final reordered = await run(
    Map.fromEntries(changed.entries.toList().reversed),
  );
  check(
    jsonEncode(rebuilt) == jsonEncode(reordered),
    'deterministic clean facts',
  );
  check(
    !rebuilt.any(
      (f) =>
          f['type'] == 'reference' &&
          f['path'] == 'client/lib/client.dart' &&
          f['target'] == 'common/lib/implementation.dart',
    ),
    'deleted target never carried into the next revision',
  );
  stdout.writeln(
    jsonEncode({'before_facts': facts.length, 'after_facts': rebuilt.length}),
  );
}
