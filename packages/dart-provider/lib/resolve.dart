import 'dart:convert';
import 'dart:io' as io;
import 'dart:typed_data';

import 'package:analyzer/dart/analysis/analysis_context_collection.dart';
import 'package:analyzer/dart/analysis/results.dart';
import 'package:analyzer/dart/ast/ast.dart';
import 'package:analyzer/dart/ast/visitor.dart';
import 'package:analyzer/dart/element/element.dart';
import 'package:analyzer/file_system/memory_file_system.dart';
import 'package:path/path.dart' as p;

/// Analyze a captured package closure. The analyzer sees only the pinned SDK,
/// the admitted Dart bodies, and an owner-generated package config.
Stream<Map<String, Object?>> resolveDart(
  String sdk,
  Map<String, String> files,
  Map<String, (String, String)> packages,
) async* {
  final fs = MemoryResourceProvider();
  final paths = fs.pathContext;
  final root = paths.rootPrefix(paths.absolute('.'));
  final sdkRoot = paths.join(root, 'sdk');
  final inputRoot = paths.join(root, 'capture');
  final sdkLib = io.Directory(p.join(sdk, 'lib'));
  for (final entry in sdkLib.listSync(recursive: true, followLinks: false)) {
    if (entry is io.File) {
      final relative = p.relative(entry.path, from: sdk);
      fs.newFileWithBytes(
        paths.join(sdkRoot, relative),
        entry.readAsBytesSync(),
      );
    }
  }
  final version = io.File(p.join(sdk, 'version'));
  fs.newFile(paths.join(sdkRoot, 'version'), version.readAsStringSync());

  String input(String relative) =>
      paths.joinAll([inputRoot, ...relative.split('/')]);
  final order = files.keys.toList()..sort();
  final byAbsolute = <String, String>{};
  for (final name in order) {
    if (!_relative(name) || !name.endsWith('.dart')) {
      throw FormatException('Invalid captured Dart path', name);
    }
    final absolute = input(name);
    byAbsolute[absolute] = name;
    fs.newFile(absolute, files[name]!);
  }
  fs.newFolder(inputRoot);
  for (final (folder, version) in packages.values) {
    if (!_relative(folder) || !RegExp(r'^3\.[0-9]{1,2}$').hasMatch(version)) {
      throw FormatException('Invalid captured package configuration');
    }
  }
  fs.newFile(
    input('.dart_tool/package_config.json'),
    jsonEncode({
      'configVersion': 2,
      'packages': [
        for (final name in packages.keys.toList()..sort())
          {
            'name': name,
            'rootUri': paths.toUri(input(packages[name]!.$1)).toString() + '/',
            'packageUri': './',
            'languageVersion': packages[name]!.$2,
          },
      ],
    }),
  );
  final collection = AnalysisContextCollection(
    resourceProvider: fs,
    includedPaths: [inputRoot],
    sdkPath: sdkRoot,
  );
  try {
    for (final name in order) {
      final absolute = input(name);
      final result = await collection
          .contextFor(absolute)
          .currentSession
          .getResolvedUnit(absolute);
      final facts = _Facts(name, files[name]!, byAbsolute);
      if (result is ResolvedUnitResult && result.content == files[name]) {
        result.unit.accept(facts);
        for (final problem in result.diagnostics) {
          facts.add(
            'diagnostic',
            problem.offset,
            problem.offset + problem.length,
            {'code': problem.diagnosticCode.lowerCaseName},
          );
        }
      } else {
        facts.add('diagnostic', 0, 0, {'code': 'CAPTURED_UNIT_UNRESOLVED'});
      }
      yield* Stream.fromIterable(facts.rows);
    }
  } finally {
    await collection.dispose();
  }
}

bool _relative(String value) => value
    .split('/')
    .every(
      (part) =>
          part.isNotEmpty &&
          part != '.' &&
          part != '..' &&
          !part.contains('\\') &&
          !part.contains(':') &&
          !part.contains('\u0000'),
    );

// Analyzer token offsets count UTF-16 code units. Build the corresponding
// byte boundaries once per unit, including tokens after supplementary runes.
Uint32List _byteOffsets(String body) {
  final offsets = Uint32List(body.length + 1);
  var codeUnit = 0;
  var byte = 0;
  for (final scalar in body.runes) {
    offsets[codeUnit++] = byte;
    if (scalar > 0xffff) offsets[codeUnit++] = byte;
    byte += scalar <= 0x7f
        ? 1
        : scalar <= 0x7ff
        ? 2
        : scalar <= 0xffff
        ? 3
        : 4;
  }
  offsets[codeUnit] = byte;
  return offsets;
}

class _Facts extends GeneralizingAstVisitor<void> {
  final String path;
  final Map<String, String> byAbsolute;
  final Uint32List offsets;
  final List<Map<String, Object?>> rows = [];

  _Facts(this.path, String body, this.byAbsolute)
    : offsets = _byteOffsets(body);

  void add(String type, int start, int end, Map<String, Object?> fields) {
    if (start < 0 || end < start || end >= offsets.length) return;
    rows.add({
      'type': type,
      'path': path,
      'start_byte': offsets[start],
      'end_byte': offsets[end],
      ...fields,
    });
  }

  void directive(
    String type,
    StringLiteral literal,
    DirectiveUri? uri, {
    bool selected = true,
  }) {
    final target =
        uri is DirectiveUriWithSource &&
            uri.relativeUriString == literal.stringValue
        ? byAbsolute[uri.source.fullName]
        : null;
    add(type, literal.offset, literal.end, {
      'uri': literal.stringValue,
      'target': target,
      'selected': selected,
    });
  }

  void symbol(String type, int offset, int end, Element? element) {
    if (element == null || element is MultiplyDefinedElement) return;
    if (element case PropertyAccessorElement(isOriginVariable: true)) {
      element = element.variable;
    }
    final fragment = element.firstFragment;
    final absolute = fragment.libraryFragment?.source.fullName;
    final target = byAbsolute[absolute];
    final name = fragment.name;
    final targetOffset = fragment.nameOffset;
    if (target == null || name == null || targetOffset == null) return;
    add(type, offset, end, {
      'target': target,
      'target_utf16': targetOffset,
      'name': name,
      'kind': element.kind.name,
      if (type == 'definition') 'signature': element.displayString(),
    });
  }

  @override
  void visitDeclaration(Declaration node) {
    final fragment = node.declaredFragment;
    final start = fragment?.nameOffset;
    final name = fragment?.name;
    if (start != null && name != null) {
      symbol('definition', start, start + name.length, fragment?.element);
    }
    super.visitDeclaration(node);
  }

  @override
  void visitSimpleIdentifier(SimpleIdentifier node) {
    if (!node.inDeclarationContext()) {
      symbol('reference', node.offset, node.end, node.element);
    }
    super.visitSimpleIdentifier(node);
  }

  @override
  void visitNamedType(NamedType node) {
    symbol('reference', node.name.offset, node.name.end, node.element);
    super.visitNamedType(node);
  }

  @override
  void visitImportDirective(ImportDirective node) {
    final resolved = node.libraryImport?.uri;
    String? selectedUri = resolved is DirectiveUriWithRelativeUriString
        ? resolved.relativeUriString
        : null;
    directive(
      'import',
      node.uri,
      resolved,
      selected: selectedUri == node.uri.stringValue,
    );
    for (final condition in node.configurations) {
      directive(
        'conditional_import',
        condition.uri,
        condition.resolvedUri,
        selected: selectedUri == condition.uri.stringValue,
      );
    }
    super.visitImportDirective(node);
  }

  @override
  void visitExportDirective(ExportDirective node) {
    final resolved = node.libraryExport?.uri;
    String? selectedUri = resolved is DirectiveUriWithRelativeUriString
        ? resolved.relativeUriString
        : null;
    directive(
      'export',
      node.uri,
      resolved,
      selected: selectedUri == node.uri.stringValue,
    );
    for (final condition in node.configurations) {
      directive(
        'conditional_export',
        condition.uri,
        condition.resolvedUri,
        selected: selectedUri == condition.uri.stringValue,
      );
    }
    super.visitExportDirective(node);
  }

  @override
  void visitPartDirective(PartDirective node) {
    directive('part', node.uri, node.partInclude?.uri);
    super.visitPartDirective(node);
  }

  @override
  void visitFormalParameter(FormalParameter node) {
    final fragment = node.declaredFragment;
    final start = fragment?.nameOffset;
    final name = fragment?.name;
    if (start != null && name != null) {
      symbol('definition', start, start + name.length, fragment?.element);
    }
    super.visitFormalParameter(node);
  }
}
