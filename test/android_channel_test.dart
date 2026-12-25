// The two ends of the Android method channel, read from source: no test here
// or in CI runs MainActivity itself, and the widget tests answer the channel
// with a fake.

import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

void main() {
  final activity = File(
    'android/app/src/main/kotlin/io/github/seweratian/mimox/MainActivity.kt',
  ).readAsStringSync();

  test('each platform channel is registered once', () {
    // A second handler on the same name silently replaces the first.
    final names = [
      for (final m in RegExp(
        r'(?:Method|Event)Channel\(messenger, "([^"]+)"\)',
      ).allMatches(activity))
        m[1]!,
    ];
    expect(names, unorderedEquals(['mimox/app', 'mimox/power-save']));
  });

  test('MainActivity answers every method the app calls', () {
    final start = activity.indexOf('private fun onMethodCall(');
    final handler = activity.substring(
      start,
      activity.indexOf('else -> result.notImplemented()', start),
    );
    final handled = {
      for (final branch in RegExp(
        r'^ {12}("\w+"(?:, "\w+")*) ->',
        multiLine: true,
      ).allMatches(handler))
        for (final name in RegExp(r'\w+').allMatches(branch[1]!)) name[0]!,
    };
    // _bool and _read pass the name on to the channel.
    final call = RegExp(
      r"(?:invoke(?:Map|List)?Method(?:<[^(]*>)?|_bool|_read)\(\s*'(\w+)'",
    );
    final called = {
      for (final file in Directory('lib').listSync(recursive: true))
        if (file is File && file.path.endsWith('.dart'))
          for (final m in call.allMatches(file.readAsStringSync())) m[1]!,
    };
    expect(called, containsAll(['ensureControlPlane', 'takeInitialLink']));
    expect(called.difference(handled), isEmpty);
    expect(handled.difference(called), isEmpty);
  });
}
