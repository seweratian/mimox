// Pure-Dart QR code image decoder for desktop and cross-platform image
// imports. Uses Flutter's built-in `dart:ui` codec to decode PNG/JPEG/WebP/
// GIF/BMP into RGBA pixels and `zxing2` to decode both normal and dark-mode
// inverted QR codes without native DLL dependencies.

import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:zxing2/qrcode.dart';

const _maxQrDimension = 1600;

/// Decodes a QR code from tightly packed RGBA8888 [rgba] bytes ([width] *
/// [height] * 4). Semi-transparent pixels are composited over white, and both
/// normal and dark-mode inverted QR codes are tried.
String? decodeQrFromRgba(Uint8List rgba, int width, int height) {
  if (width <= 0 || height <= 0 || rgba.length < width * height * 4) {
    return null;
  }
  final count = width * height;
  final pixels = Int32List(count);
  for (var i = 0, p = 0; i < count; i++, p += 4) {
    final a = rgba[p + 3];
    int r = rgba[p];
    int g = rgba[p + 1];
    int b = rgba[p + 2];
    if (a < 255) {
      final inv = 255 - a;
      r = (r * a + 255 * inv) ~/ 255;
      g = (g * a + 255 * inv) ~/ 255;
      b = (b * a + 255 * inv) ~/ 255;
    }
    pixels[i] = (0xFF << 24) | (r << 16) | (g << 8) | b;
  }

  final hints = DecodeHints()
    ..put(DecodeHintType.possibleFormats, [BarcodeFormat.qrCode])
    ..put(DecodeHintType.tryHarder)
    ..put(DecodeHintType.characterSet, 'UTF-8');

  final source = RGBLuminanceSource(width, height, pixels);
  final reader = QRCodeReader();

  for (final candidate in <LuminanceSource>[
    source,
    InvertedLuminanceSource(source),
  ]) {
    for (final bitmap in [
      BinaryBitmap(HybridBinarizer(candidate)),
      BinaryBitmap(GlobalHistogramBinarizer(candidate)),
    ]) {
      try {
        final text = reader.decode(bitmap, hints: hints).text.trim();
        if (text.isNotEmpty) return text;
      } on ReaderException {
        // Try next binarizer or inverted luminance.
      } finally {
        reader.reset();
      }
    }
  }
  return null;
}

/// Decodes a QR code from encoded image bytes (PNG, JPEG, WebP, GIF, BMP).
Future<String?> decodeQrFromImageBytes(Uint8List imageBytes) async {
  if (imageBytes.isEmpty) return null;
  ui.ImmutableBuffer? buffer;
  ui.ImageDescriptor? descriptor;
  ui.Codec? codec;
  ui.Image? image;
  try {
    buffer = await ui.ImmutableBuffer.fromUint8List(imageBytes);
    descriptor = await ui.ImageDescriptor.encoded(buffer);
    final rawW = descriptor.width;
    final rawH = descriptor.height;
    if (rawW <= 0 || rawH <= 0) return null;

    int? targetW;
    int? targetH;
    if (rawW > _maxQrDimension || rawH > _maxQrDimension) {
      if (rawW >= rawH) {
        targetW = _maxQrDimension;
      } else {
        targetH = _maxQrDimension;
      }
    }
    codec = await descriptor.instantiateCodec(
      targetWidth: targetW,
      targetHeight: targetH,
    );
    final frame = await codec.getNextFrame();
    image = frame.image;
    final byteData = await image.toByteData(format: ui.ImageByteFormat.rawRgba);
    if (byteData == null) return null;
    return decodeQrFromRgba(
      byteData.buffer.asUint8List(
        byteData.offsetInBytes,
        byteData.lengthInBytes,
      ),
      image.width,
      image.height,
    );
  } on Object {
    return null;
  } finally {
    image?.dispose();
    codec?.dispose();
    descriptor?.dispose();
    buffer?.dispose();
  }
}
