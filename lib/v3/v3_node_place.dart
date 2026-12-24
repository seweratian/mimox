import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show snack;
import '../ui/earth/geo_place.dart';
import '../ui/earth/geo_region.dart';
import 'v3_client.dart' show V3NodePlace;
import 'v3_controller.dart';
import 'v3_earth_page.dart' show nodeCity;

/// Lets the user say where node [name] is, or leave it to MimoX again.
Future<void> showNodePlaceDialog(
  BuildContext context,
  V3Controller c,
  String name,
) async {
  final done = await showDialog<bool>(
    context: context,
    builder: (_) => _NodePlaceDialog(c: c, name: name),
  );
  if (done == true && context.mounted) {
    snack(context, c.displayError ?? tr('位置已更新'));
  }
}

/// The last choice of the city menu: a place that is not in the table.
const _other = -2;

/// The first one: no city.
const _centre = -1;

class _NodePlaceDialog extends StatefulWidget {
  const _NodePlaceDialog({required this.c, required this.name});
  final V3Controller c;
  final String name;

  @override
  State<_NodePlaceDialog> createState() => _NodePlaceDialogState();
}

class _NodePlaceDialogState extends State<_NodePlaceDialog> {
  late final bool _wasSet = widget.c.locations.placeOf(widget.name) != null;
  late String? _country = widget.c.locations.regionOfNode(widget.name)?.code;

  /// Index in [places], [_centre] or [_other].
  int _city = _centre;
  final _name = TextEditingController();
  final _lat = TextEditingController();
  final _lon = TextEditingController();

  @override
  void initState() {
    super.initState();
    final region = regionByCode[_country];
    final at = region == null ? null : nodeCity(widget.c, widget.name, region);
    if (at == null) return;
    _city = places.indexWhere(
      (p) => p.country == _country && p.lat == at.lat && p.lon == at.lon,
    );
    if (_city >= 0) return;
    _city = _other;
    _name.text = at.city;
    _lat.text = '${at.lat}';
    _lon.text = '${at.lon}';
  }

  @override
  void dispose() {
    _name.dispose();
    _lat.dispose();
    _lon.dispose();
    super.dispose();
  }

  /// What the dialog says now; null while it is incomplete.
  V3NodePlace? get _place {
    final country = _country;
    if (country == null) return null;
    if (_city == _centre) return V3NodePlace(country);
    if (_city >= 0) {
      final p = places[_city];
      return V3NodePlace(
        country,
        city: p.label(english: L10n.english),
        lat: p.lat,
        lon: p.lon,
      );
    }
    final city = _name.text.trim();
    final lat = double.tryParse(_lat.text.trim());
    final lon = double.tryParse(_lon.text.trim());
    // 0,0 is what a database without an answer gives: the daemon refuses it.
    final valid =
        city.isNotEmpty &&
        city.runes.length <= 64 &&
        lat != null &&
        lon != null &&
        lat.abs() <= 90 &&
        lon.abs() <= 180 &&
        (lat != 0 || lon != 0);
    return valid ? V3NodePlace(country, city: city, lat: lat, lon: lon) : null;
  }

  Future<void> _save(V3NodePlace? place) async {
    await widget.c.locations.setPlace(widget.name, place);
    if (mounted) Navigator.pop(context, true);
  }

  Widget _field(String key, String label, TextEditingController text) =>
      TextField(
        key: Key(key),
        controller: text,
        onChanged: (_) => setState(() {}),
        decoration: InputDecoration(labelText: label, isDense: true),
      );

  @override
  Widget build(BuildContext context) {
    final english = L10n.english;
    final all = [...regions]
      ..sort((a, b) => english ? a.en.compareTo(b.en) : 0);
    return ListenableBuilder(
      listenable: widget.c,
      builder: (context, _) {
        final place = widget.c.busy ? null : _place;
        return AlertDialog(
          title: Text(tr('节点位置')),
          content: SizedBox(
            width: 380,
            child: SingleChildScrollView(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                spacing: 12,
                children: [
                  Text(widget.name, maxLines: 2),
                  DropdownMenu<String>(
                    key: const Key('v3-place-country'),
                    expandedInsets: EdgeInsets.zero,
                    menuHeight: 320,
                    enableFilter: true,
                    requestFocusOnTap: true,
                    label: Text(tr('国家或地区')),
                    initialSelection: _country,
                    onSelected: (v) => setState(() {
                      if (v == null || v == _country) return;
                      _country = v;
                      _city = _centre;
                    }),
                    dropdownMenuEntries: [
                      for (final r in all)
                        DropdownMenuEntry(
                          value: r.code,
                          label: '${flagOf(r.code)} ${english ? r.en : r.zh}',
                        ),
                    ],
                  ),
                  DropdownButtonFormField<int>(
                    key: Key('v3-place-city-$_country'),
                    isExpanded: true,
                    initialValue: _city,
                    decoration: InputDecoration(labelText: tr('城市')),
                    onChanged: (v) => setState(() => _city = v ?? _centre),
                    items: [
                      DropdownMenuItem(
                        value: _centre,
                        child: Text(tr('不指定（国家中心）')),
                      ),
                      for (final (i, p) in places.indexed)
                        if (p.country == _country)
                          DropdownMenuItem(
                            value: i,
                            child: Text(p.label(english: english)),
                          ),
                      DropdownMenuItem(value: _other, child: Text(tr('其他城市…'))),
                    ],
                  ),
                  if (_city == _other) ...[
                    _field('v3-place-name', tr('城市名称'), _name),
                    Row(
                      spacing: 12,
                      children: [
                        Expanded(
                          child: _field('v3-place-lat', tr('纬度（南纬为负）'), _lat),
                        ),
                        Expanded(
                          child: _field('v3-place-lon', tr('经度（西经为负）'), _lon),
                        ),
                      ],
                    ),
                  ],
                  Text(
                    tr('只影响地图和地区分组，不改变节点的实际出口。'),
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                ],
              ),
            ),
          ),
          actions: [
            if (_wasSet)
              TextButton(
                key: const Key('v3-place-auto'),
                onPressed: widget.c.busy ? null : () => _save(null),
                child: Text(tr('恢复自动')),
              ),
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: Text(tr('取消')),
            ),
            FilledButton(
              key: const Key('v3-place-save'),
              onPressed: place == null ? null : () => _save(place),
              child: Text(tr('保存')),
            ),
          ],
        );
      },
    );
  }
}
