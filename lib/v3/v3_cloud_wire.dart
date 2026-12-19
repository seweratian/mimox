part of 'v3_client.dart';

const appVersion = '3.0.0-beta.19';

abstract interface class CloudApi {
  Future<List<String>> davFiles(DavAccount account, {bool test = false});
  Future<void> davTransfer(
    DavAccount account,
    String name,
    String passphrase, {
    required bool restore,
  });
  Future<AppRelease> checkUpdate();
  Future<void> downloadUpdate(
    String tag,
    UpdateAsset asset,
    File file,
    void Function(double) progress,
  );
}

class DavAccount {
  const DavAccount(this.url, this.username, this.password);
  final String url, username, password;
  Map<String, String> get json => {
    'url': url,
    'username': username,
    'password': password,
  };
}

class AppRelease {
  AppRelease.fromJson(Map<String, dynamic> j)
    : tag = j['tag'] as String,
      notes = j['notes'] as String,
      available = j['available'] as bool,
      assets = [
        for (final a in j['assets'] as List)
          UpdateAsset(
            a['name'] as String,
            a['size'] as int,
            a['sha256'] as String,
          ),
      ];
  final String tag, notes;
  final bool available;
  final List<UpdateAsset> assets;
  String get version => tag.startsWith('v') ? tag.substring(1) : tag;

  UpdateAsset? forDevice({required bool android, String? abi}) {
    if (!available ||
        !RegExp(r'^\d+\.\d+\.\d+(-beta\.[1-9]\d*)?$').hasMatch(version)) {
      return null;
    }
    final prefix = 'mimox-$version';
    for (final name
        in android
            ? [
                if (abi != null) '$prefix-android-$abi.apk',
                '$prefix-android-universal.apk',
                '$prefix-android.apk',
                'app-release.apk',
              ]
            : ['$prefix-windows-x64-setup.exe', '$prefix-setup.exe']) {
      final matches = assets.where(
        (a) => a.valid && a.name.toLowerCase() == name,
      );
      if (matches.length == 1) return matches.single;
    }
    return null;
  }
}

class UpdateAsset {
  const UpdateAsset(this.name, this.size, this.digest);
  final String name, digest;
  final int size;
  bool get valid =>
      size > 0 &&
      size <= 512 << 20 &&
      RegExp(r'^[0-9a-f]{64}$').hasMatch(digest);
}

// Independently check what actually reached the local file before handoff.
Future<void> writeUpdate(
  Stream<List<int>> stream,
  File file,
  UpdateAsset asset,
  void Function(double) progress,
) async {
  if (!asset.valid) throw const FormatException();
  var received = 0;
  await file.create(exclusive: true);
  try {
    final out = await file.open(mode: FileMode.write);
    try {
      await for (final chunk in stream.timeout(const Duration(minutes: 4))) {
        received += chunk.length;
        if (received > asset.size) throw const FormatException();
        await out.writeFrom(chunk);
        progress(received / asset.size);
      }
    } finally {
      await out.close();
    }
    if (received != asset.size ||
        (await sha256.bind(file.openRead()).single).toString() !=
            asset.digest) {
      throw const FormatException();
    }
  } catch (_) {
    if (await file.exists()) await file.delete();
    rethrow;
  }
}
