import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'app.dart';
import 'models.dart';
import 'musicano_api.dart';
import 'player_widgets.dart';
import 'providers_screen.dart';

enum LibraryPage {
  home('Listen Now', Icons.home_outlined),
  discover('Discover', Icons.explore_outlined),
  songs('Songs', Icons.music_note_outlined),
  search('Search', Icons.search),
  albums('Albums', Icons.album_outlined),
  artists('Artists', Icons.people_outline),
  genres('Genres', Icons.category_outlined),
  favourites('Favourites', Icons.favorite_border),
  playlists('Playlists', Icons.playlist_play),
  history('Recently Played', Icons.history),
  downloads('Downloads', Icons.download_outlined),
  providers('Providers', Icons.cloud_outlined),
  settings('Settings', Icons.settings_outlined);

  const LibraryPage(this.label, this.icon);
  final String label;
  final IconData icon;
}

class LibraryScreen extends StatefulWidget {
  const LibraryScreen({
    required this.services,
    required this.theme,
    required this.onTheme,
    required this.onSignOut,
    super.key,
  });

  final ClientServices services;
  final ThemeMode theme;
  final ValueChanged<ThemeMode> onTheme;
  final Future<void> Function() onSignOut;

  @override
  State<LibraryScreen> createState() => _LibraryScreenState();
}

class _LibraryScreenState extends State<LibraryScreen> {
  static const _pageSize = 80;
  static const _desktopNav = [
    LibraryPage.home,
    LibraryPage.discover,
    LibraryPage.search,
    LibraryPage.songs,
    LibraryPage.albums,
    LibraryPage.artists,
    LibraryPage.genres,
    LibraryPage.favourites,
    LibraryPage.playlists,
    LibraryPage.history,
    LibraryPage.downloads,
    LibraryPage.providers,
    LibraryPage.settings,
  ];
  static const _mobileNav = [
    LibraryPage.home,
    LibraryPage.discover,
    LibraryPage.songs,
    LibraryPage.search,
  ];

  ClientServices get services => widget.services;
  MusicanoApi get api => services.api;
  String get scope => api.profile!.scope;
  LibraryPage _page = LibraryPage.home;
  final _scroll = ScrollController();
  final _search = TextEditingController();
  final _focus = FocusNode();
  List<Track> _tracks = [];
  List<Track> _recent = [];
  List<Json> _items = [];
  Set<int> _favourites = {};
  Timer? _debounce;
  Timer? _historyTimer;
  int _generation = 0;
  int? _seed;
  Json? _group;
  Json? _playlist;
  int _queueVersion = 0;
  bool _more = false;
  bool _loading = true;
  bool _queue = false;
  String? _error;

  bool get _isGrouped =>
      _page == LibraryPage.albums ||
      _page == LibraryPage.artists ||
      _page == LibraryPage.genres;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(() {
      if (_scroll.position.extentAfter < 350 && _more && !_loading) {
        unawaited(_load(append: true));
      }
    });
    _historyTimer = Timer.periodic(const Duration(minutes: 1), (_) {
      unawaited(services.playback.flushHistory());
    });
    unawaited(_load());
    unawaited(_loadFavourites());
    unawaited(services.playback.flushHistory());
  }

  @override
  void dispose() {
    _generation++;
    _scroll.dispose();
    _search.dispose();
    _focus.dispose();
    _debounce?.cancel();
    _historyTimer?.cancel();
    super.dispose();
  }

  void _select(LibraryPage page, {int? seed}) {
    _debounce?.cancel();
    setState(() {
      _page = page;
      _group = null;
      _playlist = null;
      _seed = seed;
    });
    if (_scroll.hasClients) _scroll.jumpTo(0);
    unawaited(_load());
    if (page == LibraryPage.search) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _focus.requestFocus();
      });
    }
  }

  Future<void> _load({bool append = false}) async {
    final generation = ++_generation;
    final profileScope = scope;
    final page = _page;
    final group = _group;
    final selectedPlaylist = _playlist;
    final offset = append
        ? (_tracks.isNotEmpty ? _tracks.length : _items.length)
        : 0;
    final query = page == LibraryPage.search ? _search.text.trim() : '';
    final filters = {
      'limit': _pageSize.toString(),
      'offset': offset.toString(),
      if (query.isNotEmpty) 'q': query,
      if (group != null && page == LibraryPage.albums)
        'album': group['name'] as String,
      if (group != null &&
          page == LibraryPage.albums &&
          group['artist'] is String)
        'album_artist': group['artist'] as String,
      if (group != null && page == LibraryPage.artists)
        'artist': group['name'] as String,
      if (group != null && page == LibraryPage.genres)
        'genre': group['name'] as String,
    };
    setState(() {
      _loading = true;
      _error = null;
      if (!append) {
        _tracks = [];
        _items = [];
        _recent = [];
      }
    });
    var tracks = <Track>[];
    var items = <Json>[];
    var recent = <Track>[];
    var canLoadMore = false;
    String? error;
    try {
      if (page == LibraryPage.home) {
        tracks = await api.tracks('/recommendations', query: {'limit': '16'});
        recent = await api.tracks(
          '/tracks',
          query: {'limit': '12', 'sort': 'recent'},
        );
      } else if (page == LibraryPage.discover) {
        tracks = await api.tracks(
          _seed == null ? '/discover/home' : '/recommendations',
          query: {'limit': '36', if (_seed != null) 'seed': _seed.toString()},
        );
      } else if (page == LibraryPage.favourites) {
        tracks = await api.tracks('/favourites');
        await services.cache.replaceFavourites(profileScope, tracks);
        _favourites = tracks.map((entry) => entry.id).toSet();
      } else if (page == LibraryPage.downloads) {
        tracks = await services.cache.library(
          profileScope,
          query: query,
          downloaded: true,
          limit: _pageSize,
          offset: offset,
        );
        canLoadMore = tracks.length == _pageSize;
      } else if (page == LibraryPage.providers) {
        items = _objects(await api.json('GET', '/providers'), 'providers');
      } else if (page == LibraryPage.playlists) {
        final path = selectedPlaylist == null
            ? '/playlists'
            : '/playlists/${selectedPlaylist['id']}';
        final key = '$profileScope:$path';
        Json response;
        var cached = false;
        try {
          response = await api.json('GET', path);
          await services.cache.setSetting(key, jsonEncode(response));
        } on Exception {
          final data = await services.cache.setting(key);
          if (data == null) rethrow;
          response = jsonDecode(data) as Json;
          cached = true;
          error = 'Offline. Showing the last saved playlist data.';
        }
        if (selectedPlaylist == null) {
          items = _objects(response, 'playlists');
        } else {
          tracks = await _resolve(
            _objects(response, 'items').map((item) => item['track_id'] as int),
            cacheOnly: cached,
          );
        }
      } else if (page == LibraryPage.history) {
        final seen = <int>{};
        final data = await api.json('GET', '/history', query: filters);
        tracks = _objects(data, 'events')
            .where(
              (event) =>
                  event['type'] == 'start' || event['type'] == 'complete',
            )
            .map((event) => event['track'])
            .whereType<Json>()
            .map(Track.fromJson)
            .where((track) => seen.add(track.id))
            .toList();
      } else if (_isGrouped && group == null) {
        items = _objects(
          await api.json('GET', '/${page.name}', query: filters),
          'items',
        );
        canLoadMore = items.length == _pageSize;
      } else if (page != LibraryPage.settings) {
        tracks = await api.tracks(
          page == LibraryPage.search ? '/search' : '/tracks',
          query: filters,
        );
        canLoadMore = tracks.length == _pageSize;
      }
      await services.cache.remember(profileScope, [...recent, ...tracks]);
    } on Exception catch (failure) {
      error = failure.toString();
      if (page == LibraryPage.search ||
          page == LibraryPage.songs ||
          page == LibraryPage.favourites) {
        tracks = await services.cache.library(
          profileScope,
          query: query,
          favourite: page == LibraryPage.favourites,
          limit: _pageSize,
          offset: offset,
        );
        canLoadMore = tracks.length == _pageSize;
        if (tracks.isNotEmpty) {
          error = 'Offline. Showing the library saved on this device.';
        }
      }
    }
    if (!mounted || _generation != generation) return;
    setState(() {
      _tracks = append ? [..._tracks, ...tracks] : tracks;
      _items = append ? [..._items, ...items] : items;
      _recent = recent;
      _more = canLoadMore;
      _error = error;
      _loading = false;
    });
  }

  List<Json> _objects(Json value, String key) =>
      ((value[key] as List?) ?? []).whereType<Json>().toList();

  Future<List<Track>> _resolve(
    Iterable<int> ids, {
    bool cacheOnly = false,
  }) async {
    final profileScope = scope;
    Future<Track?> load(int id) async {
      final entry = await services.cache.track(profileScope, id);
      if (cacheOnly ||
          entry?.format.isNotEmpty == true ||
          api.profile?.scope != profileScope) {
        return entry;
      }
      try {
        final data = await api.json('GET', '/tracks/$id');
        return Track.fromJson(data['track'] as Json? ?? data);
      } on Exception {
        return entry;
      }
    }

    final ordered = ids.toList();
    final unique = ordered.toSet().toList();
    final byID = <int, Track>{};
    for (var start = 0; start < unique.length; start += 8) {
      final end = (start + 8).clamp(0, unique.length);
      final batch = await Future.wait(unique.sublist(start, end).map(load));
      for (final track in batch.whereType<Track>()) {
        byID[track.id] = track;
      }
    }
    return ordered.map((id) => byID[id]).whereType<Track>().toList();
  }

  Future<void> _loadFavourites() async {
    List<Track> tracks;
    try {
      tracks = await api.tracks('/favourites');
      await services.cache.replaceFavourites(scope, tracks);
    } on Exception {
      if (!mounted || api.profile == null) return;
      tracks = await services.cache.library(
        scope,
        favourite: true,
        limit: 1000,
      );
    }
    if (mounted) {
      setState(() => _favourites = tracks.map((track) => track.id).toSet());
    }
  }

  Future<void> _favourite(Track track) async {
    final remove = _favourites.contains(track.id);
    try {
      if (remove) {
        await api.json('DELETE', '/favourites/${track.id}');
      } else {
        await api.json('POST', '/favourites', body: {'track_id': track.id});
      }
      await _loadFavourites();
      if (mounted && _page == LibraryPage.favourites) await _load();
    } on Exception catch (failure) {
      _message(failure.toString());
    }
  }

  Future<void> _play(Track track, List<Track> selection) async {
    final player = services.playback;
    try {
      await player.playTracks(
        selection,
        initialIndex: selection.indexOf(track),
        selection:
            _page == LibraryPage.discover ||
                (_page == LibraryPage.home && _tracks.contains(track))
            ? 'recommendation'
            : 'manual',
      );
    } on Exception catch (failure) {
      _message(failure.toString());
    }
  }

  void _message(String text) {
    if (mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
    }
  }

  Future<void> _createPlaylist() async {
    final name = await showDialog<String>(
      context: context,
      builder: (_) => const _PlaylistName(),
    );
    if (name == null) return;
    try {
      await api.json('POST', '/playlists', body: {'name': name});
      await _load();
    } on Exception catch (failure) {
      _message(failure.toString());
    }
  }

  Future<void> _downloadSelection() async {
    for (final track in List<Track>.of(_tracks)) {
      if (!mounted) return;
      await services.downloads.start(track);
      final result = services.downloads.progress[track.id];
      if (result?.error != null) {
        _message(result!.error!);
        return;
      }
      if (result == null || result.received < result.total) return;
    }
    _message('Selection saved offline.');
  }

  Future<void> _downloadLimit() async {
    final limit = await services.cache.setting('download_limit_mib') ?? '0';
    if (!mounted) return;
    final next = await showDialog<String>(
      context: context,
      builder: (_) => _DownloadLimit(value: limit),
    );
    if (next != null) {
      await services.cache.setSetting('download_limit_mib', next);
    }
  }

  Future<void> _addToPlaylist(Track track) async {
    try {
      final lists = _objects(await api.json('GET', '/playlists'), 'playlists');
      if (!mounted) return;
      if (lists.isEmpty) {
        _message('Create a playlist before adding tracks.');
        return;
      }
      final id = await showModalBottomSheet<int>(
        context: context,
        builder: (context) => SafeArea(
          child: ListView(
            shrinkWrap: true,
            children: [
              for (final list in lists)
                ListTile(
                  leading: const Icon(Icons.playlist_add),
                  title: Text(list['name'] as String),
                  onTap: () => Navigator.pop(context, list['id'] as int),
                ),
            ],
          ),
        ),
      );
      if (id == null) return;
      final detail = await api.json('GET', '/playlists/$id');
      await api.json(
        'PATCH',
        '/playlists/$id',
        body: {
          'version': detail['version'],
          'track_ids': [
            ..._objects(detail, 'items').map((item) => item['track_id']),
            track.id,
          ],
        },
      );
      _message('Added to playlist.');
    } on Exception catch (failure) {
      _message(failure.toString());
    }
  }

  Future<void> _saveQueue() async {
    final player = services.playback;
    try {
      final server = QueueSnapshot.fromJson(await api.json('GET', '/queue'));
      if (_queueVersion != server.version) {
        if (!mounted) return;
        final confirm = await showDialog<bool>(
          context: context,
          builder: (context) => AlertDialog(
            title: const Text('Replace the server queue?'),
            content: const Text('Another device has saved a newer queue.'),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(context, false),
                child: const Text('Cancel'),
              ),
              FilledButton(
                onPressed: () => Navigator.pop(context, true),
                child: const Text('Replace'),
              ),
            ],
          ),
        );
        if (confirm != true) return;
      }
      final next = QueueSnapshot(
        player.queue.map((track) => track.id).toList(),
        player.queue.isEmpty ? -1 : player.index,
        player.player.state.position.inMilliseconds,
        server.version,
      );
      final saved = await api.json('PUT', '/queue', body: next.toJson());
      _queueVersion = saved['version'] as int? ?? server.version + 1;
      _message('Queue saved to server.');
    } on Exception catch (failure) {
      _message(failure.toString());
    }
  }

  Future<void> _restoreQueue() async {
    try {
      final snapshot = QueueSnapshot.fromJson(await api.json('GET', '/queue'));
      final tracks = await _resolve(snapshot.trackIds);
      if (tracks.isEmpty) {
        _message('The server queue is empty.');
        return;
      }
      _queueVersion = snapshot.version;
      final index = snapshot.index.clamp(0, snapshot.trackIds.length - 1);
      final current = tracks.indexWhere(
        (track) => track.id == snapshot.trackIds[index],
      );
      await services.playback.playTracks(
        tracks,
        initialIndex: current < 0 ? 0 : current,
        start: false,
      );
      if (current >= 0) {
        await services.playback.player.seek(
          Duration(milliseconds: snapshot.positionMs),
        );
      }
    } on Exception catch (failure) {
      _message(failure.toString());
    }
  }

  Future<void> _openQueue(bool wide) async {
    if (wide) {
      setState(() => _queue = !_queue);
      return;
    }
    await showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: SizedBox(
          height: MediaQuery.sizeOf(context).height * 0.66,
          child: _queuePanel(),
        ),
      ),
    );
  }

  Widget _queuePanel() => QueuePanel(
    playback: services.playback,
    save: _saveQueue,
    restore: _restoreQueue,
  );

  void _nowPlaying() {
    Navigator.of(context).push(
      MaterialPageRoute<void>(
        builder: (_) => NowPlaying(
          services: services,
          onSimilar: (track) => _select(LibraryPage.discover, seed: track.id),
          onFavourite: _favourite,
          isFavourite: (track) => _favourites.contains(track.id),
          onAddToPlaylist: _addToPlaylist,
          onQueue: () => _openQueue(false),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) => LayoutBuilder(
    builder: (context, constraints) {
      final wide = constraints.maxWidth >= 920;
      final mobileSection = _mobileNav.indexOf(_page);
      final mobileIndex = mobileSection < 0 ? 2 : mobileSection;
      return CallbackShortcuts(
        bindings: {
          const SingleActivator(LogicalKeyboardKey.keyF, control: true): () =>
              _select(LibraryPage.search),
        },
        child: Focus(
          child: Scaffold(
            body: SafeArea(
              bottom: false,
              child: Row(
                children: [
                  if (wide) SizedBox(width: 195, child: _sidebar()),
                  Expanded(
                    child: Column(
                      children: [
                        _header(wide),
                        Expanded(child: _contents(wide)),
                      ],
                    ),
                  ),
                  if (wide && _queue)
                    SizedBox(width: 310, child: _queuePanel()),
                ],
              ),
            ),
            bottomNavigationBar: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                PlayerBar(
                  services: services,
                  compact: !wide,
                  onQueue: () => _openQueue(wide),
                  onExpand: _nowPlaying,
                  onFavourite: _favourite,
                  favourites: _favourites,
                ),
                if (!wide)
                  NavigationBar(
                    selectedIndex: mobileIndex,
                    onDestinationSelected: (index) =>
                        _select(_mobileNav[index]),
                    destinations: [
                      for (final page in _mobileNav)
                        NavigationDestination(
                          icon: Icon(page.icon),
                          label: page == LibraryPage.songs
                              ? 'Library'
                              : page == LibraryPage.home
                              ? 'Home'
                              : page.label,
                        ),
                    ],
                  ),
              ],
            ),
          ),
        ),
      );
    },
  );

  Widget _sidebar() {
    final theme = Theme.of(context);
    return Material(
      color: theme.navigationRailTheme.backgroundColor,
      child: ListView(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 20),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(10, 0, 6, 22),
            child: Row(
              children: [
                Icon(
                  Icons.graphic_eq_rounded,
                  color: theme.colorScheme.primary,
                ),
                const SizedBox(width: 8),
                Text(
                  'Musicano',
                  style: theme.textTheme.titleLarge?.copyWith(
                    fontWeight: FontWeight.w700,
                  ),
                ),
              ],
            ),
          ),
          for (final page in _desktopNav)
            ListTile(
              dense: true,
              visualDensity: VisualDensity.compact,
              leading: Icon(page.icon, size: 19),
              title: Text(page.label),
              selected: _page == page,
              selectedTileColor: theme.colorScheme.secondaryContainer,
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(10),
              ),
              onTap: () => _select(page),
            ),
        ],
      ),
    );
  }

  Widget _header(bool wide) => Padding(
    padding: EdgeInsets.fromLTRB(wide ? 28 : 16, 12, wide ? 20 : 12, 8),
    child: Row(
      children: [
        if (_group != null || _playlist != null)
          BackButton(onPressed: () => _select(_page)),
        if (_page == LibraryPage.search)
          Expanded(
            child: TextField(
              controller: _search,
              focusNode: _focus,
              textInputAction: TextInputAction.search,
              onChanged: (_) {
                _debounce?.cancel();
                _debounce = Timer(
                  const Duration(milliseconds: 275),
                  () => unawaited(_load()),
                );
              },
              decoration: const InputDecoration(
                hintText: 'Search tracks, artists and albums',
                prefixIcon: Icon(Icons.search),
                isDense: true,
              ),
            ),
          )
        else
          Expanded(
            child: Text(
              (_group?['name'] ??
                      _playlist?['name'] ??
                      (_seed == null ? _page.label : 'Song Radio'))
                  as String,
              overflow: TextOverflow.ellipsis,
              style: Theme.of(
                context,
              ).textTheme.headlineMedium?.copyWith(fontWeight: FontWeight.w700),
            ),
          ),
        if (_page == LibraryPage.playlists && _playlist == null)
          IconButton(
            tooltip: 'Create playlist',
            onPressed: _createPlaylist,
            icon: const Icon(Icons.add),
          ),
        if ((_playlist != null ||
                _page == LibraryPage.albums && _group != null) &&
            _tracks.isNotEmpty)
          IconButton(
            tooltip: 'Download listed tracks',
            onPressed: _downloadSelection,
            icon: const Icon(Icons.download_for_offline_outlined),
          ),
        if (wide && _page != LibraryPage.search)
          IconButton(
            tooltip: 'Search (Ctrl+F)',
            onPressed: () => _select(LibraryPage.search),
            icon: const Icon(Icons.search),
          ),
        IconButton(
          tooltip: 'Refresh',
          onPressed: () => _load(),
          icon: const Icon(Icons.refresh),
        ),
        if (!wide)
          PopupMenuButton<LibraryPage>(
            tooltip: 'More sections',
            onSelected: _select,
            itemBuilder: (_) => [
              for (final page in _desktopNav.where(
                (page) => !_mobileNav.contains(page),
              ))
                PopupMenuItem(value: page, child: Text(page.label)),
            ],
          ),
      ],
    ),
  );

  Widget _contents(bool wide) {
    if (_page == LibraryPage.settings) return _settings();
    if (_tracks.isEmpty && _items.isEmpty && _loading) {
      return const Center(child: CircularProgressIndicator());
    }
    final padding = EdgeInsets.fromLTRB(wide ? 28 : 16, 0, wide ? 28 : 16, 20);
    return CustomScrollView(
      controller: _scroll,
      slivers: [
        if (_error != null)
          SliverPadding(
            padding: padding.copyWith(bottom: 8),
            sliver: SliverToBoxAdapter(
              child: Material(
                color: Theme.of(context).colorScheme.errorContainer,
                borderRadius: BorderRadius.circular(12),
                child: ListTile(
                  title: Text(_error!),
                  trailing: TextButton(
                    onPressed: () => _load(),
                    child: const Text('Retry'),
                  ),
                ),
              ),
            ),
          ),
        if ((_page == LibraryPage.home || _page == LibraryPage.discover) &&
            _tracks.isNotEmpty)
          SliverPadding(
            padding: padding,
            sliver: SliverToBoxAdapter(child: _feature(wide)),
          ),
        if (_items.isNotEmpty)
          SliverPadding(
            padding: padding,
            sliver: SliverList.builder(
              itemCount: _items.length,
              itemBuilder: (_, index) => _collection(_items[index]),
            ),
          ),
        if (_tracks.isNotEmpty)
          SliverPadding(
            padding: padding,
            sliver: SliverList.builder(
              itemCount: _tracks.length,
              itemBuilder: (_, index) =>
                  _trackTile(_tracks[index], _tracks, wide),
            ),
          ),
        if (_recent.isNotEmpty)
          SliverPadding(
            padding: padding,
            sliver: SliverToBoxAdapter(
              child: Text(
                'Recently added',
                style: Theme.of(context).textTheme.titleLarge,
              ),
            ),
          ),
        if (_recent.isNotEmpty)
          SliverPadding(
            padding: padding,
            sliver: SliverList.builder(
              itemCount: _recent.length,
              itemBuilder: (_, index) =>
                  _trackTile(_recent[index], _recent, wide),
            ),
          ),
        if (_tracks.isEmpty && _items.isEmpty && _error == null)
          SliverFillRemaining(
            hasScrollBody: false,
            child: Center(
              child: Text(switch (_page) {
                LibraryPage.downloads => 'Downloaded tracks will appear here.',
                LibraryPage.favourites => 'Mark a favourite to find it here.',
                LibraryPage.playlists =>
                  'Create a playlist to start collecting tracks.',
                LibraryPage.search => 'No matching tracks.',
                LibraryPage.history =>
                  'Your recently played music will appear here.',
                _ => 'There is no music to show yet.',
              }),
            ),
          ),
        if (_loading)
          const SliverToBoxAdapter(
            child: Center(child: CircularProgressIndicator()),
          ),
      ],
    );
  }

  Widget _feature(bool wide) {
    final theme = Theme.of(context);
    final track = _tracks.first;
    return Container(
      padding: EdgeInsets.all(wide ? 24 : 14),
      decoration: BoxDecoration(
        color: theme.colorScheme.secondaryContainer,
        borderRadius: BorderRadius.circular(16),
      ),
      child: Row(
        children: [
          TrackArtwork(api: api, track: track, size: wide ? 112 : 75),
          SizedBox(width: wide ? 22 : 14),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  _page == LibraryPage.home
                      ? 'Personal Station'
                      : _seed == null
                      ? 'Discover Mix'
                      : track.title,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.headlineSmall?.copyWith(
                    fontWeight: FontWeight.w700,
                  ),
                ),
                const SizedBox(height: 4),
                if (track.reason.isNotEmpty)
                  Text(
                    track.reason,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                  ),
                const SizedBox(height: 8),
                FilledButton.icon(
                  onPressed: () {
                    if (!services.playback.autoplay) {
                      services.playback.toggleAutoplay();
                    }
                    unawaited(_play(track, _tracks));
                  },
                  label: const Text('Play'),
                  icon: const Icon(Icons.play_arrow_rounded),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _trackTile(Track track, List<Track> selection, bool wide) {
    final actions = <String, VoidCallback>{
      'Play next': () =>
          unawaited(services.playback.enqueue(track, next: true)),
      'Add to queue': () => unawaited(services.playback.enqueue(track)),
      'Start song radio': () => _select(LibraryPage.discover, seed: track.id),
      _favourites.contains(track.id) ? 'Remove favourite' : 'Favourite': () =>
          unawaited(_favourite(track)),
      'Add to playlist': () => unawaited(_addToPlaylist(track)),
      'Download original': () async {
        await services.downloads.start(track);
        if (mounted && _page == LibraryPage.downloads) await _load();
      },
      if (_page == LibraryPage.downloads)
        'Remove offline copy': () async {
          try {
            await services.downloads.remove(track);
            if (mounted) await _load();
          } on Exception catch (failure) {
            _message(failure.toString());
          }
        },
    };
    return ListTile(
      contentPadding: const EdgeInsets.symmetric(horizontal: 2, vertical: 2),
      leading: TrackArtwork(api: api, track: track, size: 44),
      title: Text(track.title, maxLines: 1, overflow: TextOverflow.ellipsis),
      subtitle: Text(
        [track.info, track.reason].where((part) => part.isNotEmpty).join(' · '),
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
      ),
      onTap: () => _play(track, selection),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (wide && track.format.isNotEmpty)
            Text(
              track.format.toUpperCase(),
              style: Theme.of(context).textTheme.labelSmall,
            ),
          ListenableBuilder(
            listenable: services.downloads,
            builder: (context, child) {
              final progress = services.downloads.progress[track.id];
              if (progress == null) return const SizedBox.shrink();
              if (progress.running) {
                return IconButton(
                  tooltip: 'Pause download',
                  onPressed: () => services.downloads.pause(track.id),
                  icon: SizedBox.square(
                    dimension: 17,
                    child: CircularProgressIndicator(value: progress.fraction),
                  ),
                );
              }
              if (progress.error != null ||
                  progress.total == 0 ||
                  progress.received < progress.total) {
                return IconButton(
                  tooltip: progress.error ?? 'Resume download',
                  onPressed: () => services.downloads.start(track),
                  icon: const Icon(Icons.download),
                );
              }
              return const Icon(
                Icons.download_done,
                size: 18,
                semanticLabel: 'Downloaded',
              );
            },
          ),
          PopupMenuButton<String>(
            tooltip: 'Track actions',
            onSelected: (key) => actions[key]!(),
            itemBuilder: (_) => [
              for (final key in actions.keys)
                PopupMenuItem(value: key, child: Text(key)),
            ],
          ),
        ],
      ),
    );
  }

  Widget _collection(Json item) {
    final name = item['name'] as String;
    final provider = _page == LibraryPage.providers;
    final capabilities = ((item['capabilities'] as List?) ?? [])
        .whereType<String>();
    final id = item['id'];
    final browsable =
        provider &&
        (id == 'musicbrainz' && capabilities.contains('search') ||
            id == 'listenbrainz' && capabilities.contains('similar'));
    return ListTile(
      leading: Icon(_page.icon),
      title: Text(name),
      subtitle: switch (_page) {
        LibraryPage.providers => Text(capabilities.join(' · ')),
        LibraryPage.albums => Text((item['artist'] as String?) ?? ''),
        _ => item['tracks'] == null ? null : Text('${item['tracks']} tracks'),
      },
      trailing: !provider || browsable ? const Icon(Icons.chevron_right) : null,
      onTap: provider
          ? browsable
                ? () => Navigator.of(context).push(
                    MaterialPageRoute<void>(
                      builder: (_) => ProviderCatalogueScreen(
                        api: api,
                        id: id as String,
                        name: name,
                        hasListenBrainz: _items.any(
                          (item) => item['id'] == 'listenbrainz',
                        ),
                      ),
                    ),
                  )
                : null
          : () {
              setState(() {
                if (_page == LibraryPage.playlists) {
                  _playlist = item;
                } else {
                  _group = item;
                }
              });
              unawaited(_load());
            },
    );
  }

  Widget _settings() => ListView(
    padding: const EdgeInsets.symmetric(horizontal: 20),
    children: [
      ListTile(
        leading: const Icon(Icons.dns_outlined),
        title: Text(api.profile!.name),
        subtitle: Text(api.profile!.username),
      ),
      ListTile(
        leading: const Icon(Icons.palette_outlined),
        title: const Text('Appearance'),
        trailing: DropdownButton<ThemeMode>(
          value: widget.theme,
          onChanged: (value) => widget.onTheme(value!),
          items: [
            for (final mode in ThemeMode.values)
              DropdownMenuItem(
                value: mode,
                child: Text(
                  mode.name[0].toUpperCase() + mode.name.substring(1),
                ),
              ),
          ],
        ),
      ),
      ListTile(
        leading: const Icon(Icons.storage),
        title: const Text('Offline storage limit'),
        onTap: _downloadLimit,
      ),
      ListTile(
        leading: const Icon(Icons.logout),
        title: const Text('Sign out'),
        onTap: widget.onSignOut,
      ),
    ],
  );
}

class _PlaylistName extends StatefulWidget {
  const _PlaylistName();

  @override
  State<_PlaylistName> createState() => _PlaylistNameState();
}

class _DownloadLimit extends StatefulWidget {
  const _DownloadLimit({required this.value});
  final String value;

  @override
  State<_DownloadLimit> createState() => _DownloadLimitState();
}

class _DownloadLimitState extends State<_DownloadLimit> {
  late final controller = TextEditingController(text: widget.value);

  @override
  void dispose() {
    controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Offline storage limit'),
    content: TextField(
      controller: controller,
      keyboardType: TextInputType.number,
      inputFormatters: [FilteringTextInputFormatter.digitsOnly],
      decoration: const InputDecoration(
        labelText: 'Limit in MiB',
        helperText: 'Enter 0 for unlimited downloads.',
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        onPressed: () {
          final value = int.tryParse(controller.text);
          if (value != null && value <= 1000000000) {
            Navigator.pop(context, value.toString());
          }
        },
        child: const Text('Save'),
      ),
    ],
  );
}

class _PlaylistNameState extends State<_PlaylistName> {
  final controller = TextEditingController();

  @override
  void dispose() {
    controller.dispose();
    super.dispose();
  }

  void _submit() {
    final name = controller.text.trim();
    if (name.isNotEmpty) Navigator.pop(context, name);
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Create playlist'),
    content: TextField(
      controller: controller,
      autofocus: true,
      onSubmitted: (_) => _submit(),
      decoration: const InputDecoration(labelText: 'Playlist name'),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(onPressed: _submit, child: const Text('Create')),
    ],
  );
}
