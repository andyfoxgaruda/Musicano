import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'models.dart';
import 'musicano_api.dart';

class ProviderCatalogueScreen extends StatefulWidget {
  const ProviderCatalogueScreen({
    required this.api,
    required this.id,
    required this.name,
    required this.hasListenBrainz,
    this.recordingId,
    super.key,
  });

  final MusicanoApi api;
  final String id;
  final String name;
  final bool hasListenBrainz;
  final String? recordingId;

  @override
  State<ProviderCatalogueScreen> createState() =>
      _ProviderCatalogueScreenState();
}

class _ProviderCatalogueScreenState extends State<ProviderCatalogueScreen> {
  late final controller = TextEditingController(text: widget.recordingId);
  List<Json>? results;
  String? error;
  bool busy = false;

  bool get similarity => widget.id == 'listenbrainz';
  static final _recordingID = RegExp(
    r'^[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$',
  );

  @override
  void initState() {
    super.initState();
    if (widget.recordingId != null) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _search();
      });
    }
  }

  @override
  void dispose() {
    controller.dispose();
    super.dispose();
  }

  Future<void> _search() async {
    final query = controller.text.trim();
    if (busy || query.isEmpty) return;
    if (similarity && !_recordingID.hasMatch(query)) {
      setState(() => error = 'Enter a valid MusicBrainz recording ID.');
      return;
    }
    setState(() {
      busy = true;
      error = null;
      results = null;
    });
    try {
      final data = await widget.api.json(
        'GET',
        similarity
            ? '/providers/listenbrainz/similar'
            : '/providers/musicbrainz/search',
        query: {similarity ? 'mbid' : 'q': query},
      );
      final values = ((data['recordings'] as List?) ?? [])
          .whereType<Json>()
          .toList();
      if (mounted) setState(() => results = values);
    } on Exception catch (failure) {
      if (mounted) setState(() => error = failure.toString());
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  void _similar(String id) {
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => ProviderCatalogueScreen(
          api: widget.api,
          id: 'listenbrainz',
          name: 'ListenBrainz',
          recordingId: id,
          hasListenBrainz: true,
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(title: Text(widget.name)),
    body: SafeArea(
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 18),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            const Padding(
              padding: EdgeInsets.only(bottom: 12),
              child: Text(
                'Catalogue metadata only. These recordings are unavailable for playback.',
              ),
            ),
            TextField(
              controller: controller,
              textInputAction: TextInputAction.search,
              onSubmitted: (_) => _search(),
              decoration: InputDecoration(
                labelText: similarity
                    ? 'MusicBrainz recording ID'
                    : 'Search recordings',
                suffixIcon: IconButton(
                  onPressed: busy ? null : _search,
                  tooltip: similarity
                      ? 'Find similar recordings'
                      : 'Search MusicBrainz',
                  icon: const Icon(Icons.search),
                ),
              ),
            ),
            if (busy)
              const Padding(
                padding: EdgeInsets.only(top: 12),
                child: LinearProgressIndicator(),
              ),
            if (error != null)
              ListTile(
                leading: const Icon(Icons.info_outline),
                title: Text(error!),
                trailing: TextButton(
                  onPressed: _search,
                  child: const Text('Retry'),
                ),
              ),
            if (results?.isEmpty == true)
              const Expanded(
                child: Center(child: Text('No recordings found.')),
              ),
            if (results case final items? when items.isNotEmpty)
              Expanded(
                child: ListView.builder(
                  itemCount: items.length,
                  itemBuilder: (_, index) => _result(items[index]),
                ),
              ),
          ],
        ),
      ),
    ),
  );

  Widget _result(Json value) {
    final id = value['mbid'] as String? ?? '';
    final credits = ((value['artists'] as List?) ?? [])
        .whereType<Json>()
        .map(
          (artist) => '${artist['name'] ?? ''}${artist['join_phrase'] ?? ''}',
        )
        .join();
    final releases = ((value['releases'] as List?) ?? [])
        .whereType<Json>()
        .map(
          (release) => [
            release['title'],
            release['date'],
          ].whereType<String>().where((s) => s.isNotEmpty).join(' · '),
        )
        .where((s) => s.isNotEmpty)
        .take(3);
    return ListTile(
      title: Text(
        value['title'] as String? ?? '',
        maxLines: 2,
        overflow: TextOverflow.ellipsis,
      ),
      subtitle: Text(
        [credits, ...releases].where((part) => part.isNotEmpty).join('\n'),
      ),
      trailing: !_recordingID.hasMatch(id)
          ? null
          : PopupMenuButton<bool>(
              tooltip: 'Recording actions',
              onSelected: (findSimilar) async {
                if (findSimilar) {
                  _similar(id);
                } else {
                  await Clipboard.setData(
                    ClipboardData(
                      text: 'https://musicbrainz.org/recording/$id',
                    ),
                  );
                  if (mounted) {
                    ScaffoldMessenger.of(context).showSnackBar(
                      const SnackBar(content: Text('MusicBrainz link copied.')),
                    );
                  }
                }
              },
              itemBuilder: (_) => [
                const PopupMenuItem(
                  value: false,
                  child: Text('Copy MusicBrainz link'),
                ),
                if (widget.hasListenBrainz)
                  const PopupMenuItem(
                    value: true,
                    child: Text('Find similar recordings'),
                  ),
              ],
            ),
    );
  }
}
