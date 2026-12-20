import 'dart:ui' as ui;

import 'package:flutter/services.dart' show rootBundle;

/// Decode directly from the engine asset buffer, without a second copy of
/// the encoded bytes. Only the returned image outlives this operation.
Future<ui.Image> decodeEarthTexture(String path, {int? size}) async {
  final buffer = await rootBundle.loadBuffer(path);
  try {
    final descriptor = await ui.ImageDescriptor.encoded(buffer);
    try {
      final codec = await descriptor.instantiateCodec(
        targetWidth: size,
        targetHeight: size,
      );
      try {
        return (await codec.getNextFrame()).image;
      } finally {
        codec.dispose();
      }
    } finally {
      descriptor.dispose();
    }
  } finally {
    buffer.dispose();
  }
}
