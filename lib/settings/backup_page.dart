import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../importing/profile_importer.dart' show readImportFile;
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart';

bool hasCloud(AppController c) => [
  'webdav.test',
  'webdav.list',
  'webdav.upload',
  'webdav.restore',
].every(c.supports);

class BackupPage extends StatefulWidget {
  const BackupPage(this.c, {super.key});
  final AppController c;
  @override
  State<BackupPage> createState() => _BackupPageState();
}

class _BackupPageState extends State<BackupPage> {
  AppController get c => widget.c;
  DavAccount? cfg;
  String name = 'backup.mimoxbak';
  int lastSync = 0;
  String? _busyText;
  bool get _busy => _busyText != null || c.busy;
  Future<T?> _run<T>(String title, Future<T> Function() action) async {
    if (!mounted || _busy) return null;
    setState(() => _busyText = title);
    try {
      return await action();
    } catch (e) {
      if (mounted) {
        snack(
          context,
          e is ApiException ? tr('操作失败：{0}', [e.code]) : tr('操作失败，请检查文件或连接'),
        );
      }
      return null;
    } finally {
      if (mounted) setState(() => _busyText = null);
    }
  }

  Future<void> _export() async {
    final pass = await _askNewPassphrase();
    if (pass == null || !mounted) return;
    await _run(tr('正在生成备份...'), () async {
      final bytes = await c.exportBackup(passphrase: pass);
      if (!mounted) return;
      if (bytes == null) {
        snack(context, c.displayError ?? tr('操作失败，请检查文件或连接'));
        return;
      }
      final stamp = DateTime.now().toIso8601String().substring(0, 10);
      final saved = await FilePicker.saveFile(
        dialogTitle: tr('保存备份'),
        fileName: 'MimoX-v3-$stamp.${pass.isEmpty ? 'zip' : 'mimoxbak'}',
        bytes: bytes,
      );
      if (mounted) snack(context, saved == null ? tr('已取消') : tr('备份已保存'));
    });
  }

  Future<void> _import() async {
    final bytes = await _run(tr('选择备份'), () async {
      final file = await FilePicker.pickFile(dialogTitle: tr('选择备份'));
      if (file == null) return null;
      final advertised = c.hello?.maxArchiveBytes ?? 0;
      const max = 264 << 20;
      final limit = advertised > 0 && advertised < max ? advertised : max;
      final data = await readImportFile(file, limit);
      if (data == null && mounted) {
        snack(context, tr('文件超过 {0} 或大小未知，无法导入', [fmtBytes(limit)]));
      }
      return data;
    });
    if (bytes == null || !mounted) return;
    final sealed =
        bytes.length >= 8 && String.fromCharCodes(bytes.take(8)) == 'MIMOXBK1';
    await _restore(sealed, (pass) => c.importBackup(bytes, passphrase: pass));
  }

  Future<void> _restore(
    bool sealed,
    Future<bool> Function(String) restore,
  ) async {
    final pass = sealed
        ? await promptText(context, tr('输入备份口令'), ok: tr('解密'), obscure: true)
        : '';
    if (!mounted || pass == null || sealed && pass.isEmpty) return;
    if (!await confirm(
      context,
      tr('恢复备份'),
      tr('恢复会先断开连接，并替换全部配置和设置。继续？'),
      ok: tr('恢复'),
      danger: true,
    )) {
      return;
    }
    final ok = await _run(tr('正在解密并校验备份...'), () => restore(pass));
    if (mounted && ok != null) {
      snack(context, ok ? tr('已恢复') : c.displayError ?? tr('操作失败，请检查文件或连接'));
    }
  }

  Future<bool> _configureWebDav() async {
    var url = cfg?.url ?? '',
        user = cfg?.username ?? '',
        password = cfg?.password ?? '',
        file = name;
    var obscure = true, testing = false;
    String? status;
    final saved = await showDialog<bool>(
      context: context,
      builder: (dialog) => StatefulBuilder(
        builder: (context, set) {
          DavAccount? draft() {
            final uri = Uri.tryParse(url.trim());
            if (uri == null ||
                uri.scheme != 'https' ||
                uri.host.isEmpty ||
                uri.userInfo.isNotEmpty ||
                uri.hasQuery ||
                uri.hasFragment ||
                user.trim().isEmpty ||
                password.isEmpty ||
                !file.trim().endsWith('.mimoxbak') ||
                file.trim().startsWith('.') ||
                file.contains(RegExp(r'[/\\%?#:]'))) {
              set(() => status = tr('请输入 HTTPS 目录、账号、密码和 .mimoxbak 文件名'));
              return null;
            }
            return DavAccount(url.trim(), user.trim(), password);
          }

          return AlertDialog(
            title: Text(tr('配置 WebDAV')),
            scrollable: true,
            content: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  c.remote
                      ? tr('账号和密码将通过加密连接发送给当前远程设备，仅本页保留。')
                      : tr('使用公网 HTTPS 地址，上传时可创建末级目录。关闭本页后清除账号和密码。'),
                ),
                TextFormField(
                  initialValue: url,
                  enabled: !testing,
                  onChanged: (v) => url = v,
                  keyboardType: TextInputType.url,
                  decoration: InputDecoration(
                    labelText: tr('服务器地址'),
                    hintText: 'https://dav.jianguoyun.com/dav/',
                  ),
                ),
                TextFormField(
                  initialValue: user,
                  enabled: !testing,
                  onChanged: (v) => user = v,
                  decoration: InputDecoration(labelText: tr('用户名')),
                ),
                TextFormField(
                  initialValue: password,
                  enabled: !testing,
                  onChanged: (v) => password = v,
                  obscureText: obscure,
                  decoration: InputDecoration(
                    labelText: tr('密码 / 应用密码'),
                    suffixIcon: IconButton(
                      tooltip: obscure ? tr('显示') : tr('隐藏'),
                      icon: Icon(
                        obscure ? Icons.visibility : Icons.visibility_off,
                      ),
                      onPressed: () => set(() => obscure = !obscure),
                    ),
                  ),
                ),
                TextFormField(
                  initialValue: file,
                  enabled: !testing,
                  onChanged: (v) => file = v,
                  decoration: InputDecoration(labelText: tr('备份文件名')),
                ),
                const SizedBox(height: 8),
                OutlinedButton.icon(
                  icon: const Icon(Icons.wifi_tethering),
                  label: Text(testing ? tr('正在测试…') : tr('测试连接')),
                  onPressed: testing
                      ? null
                      : () async {
                          final account = draft();
                          if (account == null) return;
                          set(() {
                            testing = true;
                            status = null;
                          });
                          try {
                            await c.api.davFiles(account, test: true);
                            status = tr('连接成功');
                          } catch (_) {
                            status = tr('连接失败，请检查目录和凭据');
                          }
                          if (context.mounted) set(() => testing = false);
                        },
                ),
                if (status != null) Text(status!),
              ],
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(context),
                child: Text(tr('取消')),
              ),
              FilledButton(
                onPressed: testing
                    ? null
                    : () {
                        final account = draft();
                        if (account == null) return;
                        cfg = account;
                        name = file.trim();
                        lastSync = 0;
                        Navigator.pop(context, true);
                      },
                child: Text(tr('保存')),
              ),
            ],
          );
        },
      ),
    );
    if (mounted) setState(() {});
    return saved == true && mounted;
  }

  Future<void> _webdavUpload() async {
    if (cfg == null && !await _configureWebDav() || !mounted) return;
    final pass = await _askNewPassphrase(
      requireEncryption: true,
      title: tr('加密上传到 WebDAV'),
      okLabel: tr('加密上传'),
    );
    if (pass == null || !mounted) return;
    if (!await confirm(
      context,
      tr('加密上传到云端'),
      tr('上传到 {0}，同名备份将被覆盖。', [name]),
      ok: tr('加密上传'),
    )) {
      return;
    }
    await _run(tr('正在加密并上传到 WebDAV...'), () async {
      await c.api.davTransfer(cfg!, name, pass, restore: false);
      lastSync = DateTime.now().millisecondsSinceEpoch;
      if (mounted) snack(context, tr('已加密上传到 WebDAV'));
    });
  }

  Future<void> _webdavDownload() async {
    if (cfg == null && !await _configureWebDav() || !mounted) return;
    final names = await _run(tr('正在读取备份列表…'), () => c.api.davFiles(cfg!));
    if (!mounted || names == null) return;
    if (names.isEmpty) {
      snack(context, tr('没有可恢复的云端备份'));
      return;
    }
    final chosen = await showDialog<String>(
      context: context,
      builder: (d) => AlertDialog(
        title: Text(tr('选择备份')),
        content: SizedBox(
          width: 420,
          height: 280,
          child: ListView.builder(
            itemCount: names.length,
            itemBuilder: (_, i) => ListTile(
              title: Text(names[i]),
              onTap: () => Navigator.pop(d, names[i]),
            ),
          ),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(d), child: Text(tr('取消'))),
        ],
      ),
    );
    if (chosen == null || !mounted) return;
    await _restore(true, (pass) => c.restoreCloud(cfg!, chosen, pass));
  }

  /// Empty string = no encryption (after an explicit warning); null = cancel.
  /// When [requireEncryption] is true (WebDAV cloud sync), plaintext is forbidden.
  Future<String?> _askNewPassphrase({
    bool requireEncryption = false,
    String? title,
    String? okLabel,
  }) async {
    var a = "";
    var b = "";
    var encrypt = true;
    String? err;

    return await showDialog<String>(
      context: context,
      builder: (c) => StatefulBuilder(
        builder: (c, set) => AlertDialog(
          title: Text(title ?? tr('备份')),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  requireEncryption
                      ? tr(
                          '云端同步始终使用 AES-256-GCM 加密（Argon2id 派生口令），不会上传明文；请牢记口令。',
                        )
                      : tr('备份里有订阅地址、节点密码和私钥，请妥善保管。'),
                ),
                if (!requireEncryption)
                  SwitchListTile(
                    contentPadding: EdgeInsets.zero,
                    title: Text(tr('加密（推荐）')),
                    subtitle: Text(tr('AES-256-GCM，口令经 Argon2id 派生；忘记口令就无法恢复')),
                    value: encrypt,
                    onChanged: (v) => set(() => encrypt = v),
                  ),
                if (encrypt || requireEncryption) ...[
                  TextField(
                    onChanged: (v) => a = v,
                    obscureText: true,
                    decoration: InputDecoration(labelText: tr('口令')),
                  ),
                  TextField(
                    onChanged: (v) => b = v,
                    obscureText: true,
                    decoration: InputDecoration(
                      labelText: tr('再输一次'),
                      errorText: err,
                    ),
                  ),
                ] else
                  Text(
                    tr('不加密的备份任何人拿到都能读取全部节点和订阅。'),
                    style: TextStyle(color: Theme.of(c).colorScheme.error),
                  ),
              ],
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(c),
              child: Text(tr('取消')),
            ),
            FilledButton(
              onPressed: () {
                if (!requireEncryption && !encrypt) return Navigator.pop(c, '');
                if (a.trim().length < 6) {
                  return set(() => err = tr('口令至少 6 个字符'));
                }
                if (a != b) {
                  return set(() => err = tr('两次输入不一样'));
                }
                Navigator.pop(c, a);
              },
              child: Text(okLabel ?? tr('导出')),
            ),
          ],
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final tt = Theme.of(context).textTheme;

    return ListenableBuilder(
      listenable: c,
      builder: (_, child) => Scaffold(
        appBar: AppBar(title: Text(tr('备份与恢复'))),
        body: AdaptiveListView(
          children: [
            if (_busy) ...[
              const LinearProgressIndicator(),
              if (_busyText != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                  child: Text(
                    _busyText!,
                    style: tt.bodySmall?.copyWith(color: cs.onSurfaceVariant),
                  ),
                ),
            ],
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
              child: Text(tr('本地备份'), style: tt.titleSmall),
            ),
            ListTile(
              leading: const Icon(Icons.upload_file),
              title: Text(tr('导出备份')),
              subtitle: Text(tr('配置、节点、覆写、规则、订阅原文、规则集缓存和设置')),
              enabled: !_busy && c.allows('backup.export'),
              onTap: _export,
            ),
            ListTile(
              leading: const Icon(Icons.settings_backup_restore),
              title: Text(tr('从备份恢复')),
              subtitle: Text(tr('支持加密（.mimoxbak）和未加密（.zip）的备份；可以在全新安装上恢复')),
              enabled: !_busy && c.allows('backup.import'),
              onTap: _import,
            ),
            if (hasCloud(c)) ...[
              const Divider(height: 24),
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
                child: Text(tr('WebDAV 加密云同步'), style: tt.titleSmall),
              ),
              ListTile(
                leading: const Icon(Icons.cloud_outlined),
                title: Text(tr('WebDAV 服务器')),
                subtitle: Text(
                  cfg != null
                      ? '${Uri.parse(cfg!.url).host} · $name'
                      : tr('未配置（支持坚果云、Nextcloud、Alist 等）'),
                ),
                trailing: const Icon(Icons.edit_outlined),
                enabled: !_busy,
                onTap: _configureWebDav,
              ),
              ListTile(
                leading: const Icon(Icons.cloud_upload_outlined),
                title: Text(tr('加密上传到云端')),
                subtitle: Text(
                  lastSync > 0
                      ? tr('上次同步：{0} · 始终以 .mimoxbak 加密上传', [fmtTime(lastSync)])
                      : tr('始终使用 AES-256-GCM 加密上传，不上传明文'),
                ),
                enabled: !_busy,
                onTap: _webdavUpload,
              ),
              ListTile(
                leading: const Icon(Icons.cloud_download_outlined),
                title: Text(tr('从云端下载恢复')),
                subtitle: Text(tr('下载云端 .mimoxbak 并用口令解密恢复')),
                enabled: !_busy,
                onTap: _webdavDownload,
              ),
            ],
          ],
        ),
      ),
    );
  }
}
