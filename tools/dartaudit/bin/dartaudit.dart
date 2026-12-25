// Lists declarations in lib/ that nothing in lib/ uses.
//
// Resolves the app with the Dart analyzer, so names that merely look alike
// are told apart. Tests do not count as use: code only a test needs belongs
// in the test, or is marked @visibleForTesting. A member overriding one from
// outside lib/ is used by whoever calls that one.
//
//   dart run bin/dartaudit.dart <repository> [keep file]
import 'dart:io';

import 'package:analyzer/dart/analysis/analysis_context_collection.dart';
import 'package:analyzer/dart/analysis/results.dart';
import 'package:analyzer/dart/ast/ast.dart';
import 'package:analyzer/dart/ast/visitor.dart';
import 'package:analyzer/dart/element/element.dart';
import 'package:path/path.dart' as p;

Future<void> main(List<String> args) async {
  final root = p.normalize(p.absolute(args.first));
  final lib = p.join(root, 'lib');
  final contexts = AnalysisContextCollection(includedPaths: [lib]);
  final units = <ResolvedUnitResult>[];
  for (final context in contexts.contexts) {
    for (final file in context.contextRoot.analyzedFiles()) {
      if (!file.endsWith('.dart')) continue;
      final unit = await context.currentSession.getResolvedUnit(file);
      if (unit is! ResolvedUnitResult) {
        throw StateError('$file could not be resolved');
      }
      units.add(unit);
    }
  }

  final uses = _Uses();
  final declared = <Element, String>{};
  for (final unit in units) {
    unit.unit.accept(uses);
    final file = p.relative(unit.path, from: root).replaceAll(r'\', '/');
    unit.unit.accept(
      _Declarations((element, offset) {
        final line = unit.lineInfo.getLocation(offset).lineNumber;
        declared[element] = '$file:$line';
      }),
    );
  }

  final kept = <String, bool>{
    if (args.length > 1)
      for (final line in File(args[1]).readAsLinesSync())
        if (line.startsWith('lib/')) line.split(' ').first: false,
  };
  final lines = <String>[];
  declared.forEach((element, at) {
    if (uses.elements.contains(element) || _overrides(element, uses)) return;
    final owner = element.enclosingElement;
    final name = owner is InstanceElement
        ? '${owner.name}.${element.name}'
        : '${element.name}';
    final key = '${at.split(':').first}#$name';
    if (kept.containsKey(key)) {
      kept[key] = true;
    } else {
      lines.add('$at: unused ${element.kind.displayName} $name');
    }
  });
  kept.forEach((key, unused) {
    if (!unused) lines.add('$key is kept but used or gone: drop it');
  });
  lines.sort();
  lines.forEach(print);
  print('lib: ${declared.length} declarations, ${lines.length} findings');
  if (lines.isNotEmpty) exitCode = 1;
}

/// The element a use counts for: a getter or setter stands for its variable.
Element? _base(Element? element) {
  final base = element?.baseElement;
  return base is PropertyAccessorElement ? base.variable.baseElement : base;
}

/// Whether [element] overrides a member of the framework, or one in use.
bool _overrides(Element element, _Uses uses) {
  final owner = element.enclosingElement;
  final name = element.name;
  if (owner is! InterfaceElement || name == null) return false;
  for (final type in owner.allSupertypes) {
    final from = type.element;
    final member =
        from.getMethod(name) ??
        from.getField(name) ??
        from.getGetter(name)?.variable ??
        from.getSetter(name)?.variable;
    if (member == null) continue;
    if (!from.library.uri.toString().startsWith('package:mimox/') ||
        uses.elements.contains(member.baseElement)) {
      return true;
    }
  }
  return false;
}

class _Uses extends RecursiveAstVisitor<void> {
  final elements = <Element>{};

  void _use(Element? element) {
    final base = _base(element);
    if (base != null) elements.add(base);
  }

  @override
  void visitSimpleIdentifier(SimpleIdentifier node) {
    final onlySet =
        node.parent is ConstructorFieldInitializer &&
            (node.parent! as ConstructorFieldInitializer).fieldName == node ||
        node.inSetterContext() && !node.inGetterContext();
    if (!node.inDeclarationContext() && !onlySet) _use(node.element);
    super.visitSimpleIdentifier(node);
  }

  @override
  void visitNamedType(NamedType node) {
    // `class _FooState extends State<Foo>` alone does not use Foo.
    _use(node.element);
    super.visitNamedType(node);
  }

  @override
  void visitAssignmentExpression(AssignmentExpression node) {
    _use(node.readElement);
    // Writing a plain field does not use it; calling a setter does.
    final written = node.writeElement?.baseElement;
    if (written is SetterElement && written.isOriginDeclaration) _use(written);
    super.visitAssignmentExpression(node);
  }

  @override
  void visitBinaryExpression(BinaryExpression node) {
    _use(node.element);
    super.visitBinaryExpression(node);
  }

  @override
  void visitIndexExpression(IndexExpression node) {
    _use(node.element);
    super.visitIndexExpression(node);
  }

  @override
  void visitConstructorName(ConstructorName node) {
    _use(node.element);
    super.visitConstructorName(node);
  }

  @override
  void visitInstanceCreationExpression(InstanceCreationExpression node) {
    _use(node.constructorName.element);
    super.visitInstanceCreationExpression(node);
  }

  @override
  void visitExtensionOverride(ExtensionOverride node) {
    _use(node.element);
    super.visitExtensionOverride(node);
  }

  @override
  void visitPatternField(PatternField node) {
    _use(node.element);
    super.visitPatternField(node);
  }
}

class _Declarations extends RecursiveAstVisitor<void> {
  _Declarations(this.found);

  final void Function(Element element, int offset) found;

  void _add(Element? element, AstNode node) {
    if (element == null || element.name == null || element.name == 'main') {
      return;
    }
    final base = _base(element)!;
    final variable = base is PropertyInducingElement ? base : null;
    if (base.metadata.hasVisibleForTesting ||
        (variable?.getter?.metadata.hasVisibleForTesting ?? false)) {
      return;
    }
    found(base, node.offset);
  }

  @override
  void visitFunctionDeclaration(FunctionDeclaration node) {
    if (node.parent is CompilationUnit) {
      _add(node.declaredFragment?.element, node);
    }
    super.visitFunctionDeclaration(node);
  }

  @override
  void visitMethodDeclaration(MethodDeclaration node) {
    if (!node.isOperator) _add(node.declaredFragment?.element, node);
    super.visitMethodDeclaration(node);
  }

  @override
  void visitVariableDeclaration(VariableDeclaration node) {
    final list = node.parent?.parent;
    if (list is FieldDeclaration || list is TopLevelVariableDeclaration) {
      _add(node.declaredFragment?.element, node);
    }
    super.visitVariableDeclaration(node);
  }

  @override
  void visitClassDeclaration(ClassDeclaration node) {
    _add(node.declaredFragment?.element, node);
    super.visitClassDeclaration(node);
  }

  @override
  void visitEnumDeclaration(EnumDeclaration node) {
    _add(node.declaredFragment?.element, node);
    super.visitEnumDeclaration(node);
  }

  @override
  void visitEnumConstantDeclaration(EnumConstantDeclaration node) {
    _add(node.declaredFragment?.element, node);
    super.visitEnumConstantDeclaration(node);
  }

  @override
  void visitMixinDeclaration(MixinDeclaration node) {
    _add(node.declaredFragment?.element, node);
    super.visitMixinDeclaration(node);
  }

  @override
  void visitGenericTypeAlias(GenericTypeAlias node) {
    _add(node.declaredFragment?.element, node);
    super.visitGenericTypeAlias(node);
  }
}
