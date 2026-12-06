import 'dart:async';
import 'dart:io';
import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:flutter/material.dart';
import 'package:media_kit/media_kit.dart' as mpv;

import 'app.dart';
import 'models.dart';
import 'musicano_api.dart';
import 'playback.dart';

class TrackArtwork extends StatelessWidget {
  const TrackArtwork({
    required this.api,
    required this.track,
    required this.size,
    super.key,
  });
  final MusicanoApi api;
  final Track? track;
  final double size;

  static final _requests = <String, Future<Uint8List>>{};

  static Future<Uint8List> bytes(MusicanoApi api, Track track) {
    final key = '${api.profile?.scope}/${track.id}';
    return _requests.putIfAbsent(key, () async {
      if (_requests.length > 64) _requests.remove(_requests.keys.first);
      try {
        final bytes = await api.artwork(track.id);
        if (bytes.isNotEmpty) return Uint8List.fromList(bytes);
      } on Exception {
        // Music remains playable while optional artwork is unavailable.
      }
      _requests.remove(key);
      return Uint8List(0);
    });
  }

  @override
  Widget build(BuildContext context) {
    final colors = Theme.of(context).colorScheme;
    final entry = track;
    final fallback = ColoredBox(
      color: colors.surfaceContainerHighest,
      child: Center(
        child: Icon(
          Icons.album_outlined,
          color: colors.onSurfaceVariant,
          size: size * .45,
        ),
      ),
    );
    return ClipRRect(
      borderRadius: BorderRadius.circular(size > 70 ? 12 : 6),
      child: SizedBox.square(
        dimension: size,
        child: entry == null || !entry.artwork
            ? fallback
            : FutureBuilder(
                key: ValueKey(entry.id),
                future: bytes(api, entry),
                builder: (_, snapshot) => snapshot.data?.isNotEmpty == true
                    ? Image.memory(
                        snapshot.data!,
                        fit: BoxFit.cover,
                        cacheWidth: (size * 2).clamp(64, 768).round(),
                        errorBuilder: (_, _, _) => fallback,
                      )
                    : fallback,
              ),
      ),
    );
  }
}

class PlayerBar extends StatelessWidget {
  const PlayerBar({
    required this.services,
    required this.compact,
    required this.onQueue,
    required this.onExpand,
    required this.onFavourite,
    required this.favourites,
    super.key,
  });
  final ClientServices services;
  final bool compact;
  final VoidCallback onQueue;
  final VoidCallback onExpand;
  final ValueChanged<Track> onFavourite;
  final Set<int> favourites;

  @override
  Widget build(BuildContext context) {
    final playback = services.playback;
    return ListenableBuilder(
      listenable: playback,
      builder: (context, _) {
        final track = playback.current;
        if (track == null && compact) return const SizedBox.shrink();
        return Material(
          color: Theme.of(context).colorScheme.surfaceContainer,
          child: SafeArea(
            top: false,
            bottom: !compact,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
              child: compact
                  ? Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        _CompactProgress(playback: playback),
                        Row(
                          children: [
                            Expanded(child: _track(context, track)),
                            _playButton(playback),
                            IconButton(
                              onPressed: playback.next,
                              tooltip: 'Next track',
                              icon: const Icon(Icons.skip_next),
                            ),
                          ],
                        ),
                      ],
                    )
                  : Row(
                      children: [
                        Expanded(child: _track(context, track)),
                        Flexible(
                          flex: 2,
                          child: Column(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              PlaybackControls(playback: playback),
                              PositionBar(playback: playback),
                            ],
                          ),
                        ),
                        Expanded(
                          child: Row(
                            mainAxisAlignment: MainAxisAlignment.end,
                            children: [
                              if (track != null)
                                IconButton(
                                  onPressed: () => onFavourite(track),
                                  tooltip: 'Favourite',
                                  icon: Icon(
                                    favourites.contains(track.id)
                                        ? Icons.favorite
                                        : Icons.favorite_border,
                                  ),
                                ),
                              VolumeControl(playback: playback),
                              IconButton(
                                onPressed: onQueue,
                                tooltip: 'Queue',
                                icon: const Icon(Icons.queue_music),
                              ),
                            ],
                          ),
                        ),
                      ],
                    ),
            ),
          ),
        );
      },
    );
  }

  Widget _track(BuildContext context, Track? track) => InkWell(
    onTap: track == null ? null : onExpand,
    child: Row(
      children: [
        TrackArtwork(api: services.api, track: track, size: 44),
        const SizedBox(width: 10),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                track?.title ?? 'Choose something to play',
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
              if (track != null)
                Text(
                  track.displayArtist,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: Theme.of(context).textTheme.labelMedium,
                ),
            ],
          ),
        ),
      ],
    ),
  );
}

Widget _playButton(MusicPlayback playback) => IconButton.filled(
  onPressed: playback.current == null ? null : playback.toggle,
  tooltip: playback.isPlaying ? 'Pause' : 'Play',
  icon: Icon(
    playback.isPlaying ? Icons.pause_rounded : Icons.play_arrow_rounded,
  ),
);

class PlaybackControls extends StatelessWidget {
  const PlaybackControls({required this.playback, super.key});
  final MusicPlayback playback;

  @override
  Widget build(BuildContext context) => Row(
    mainAxisAlignment: MainAxisAlignment.center,
    children: [
      IconButton(
        isSelected: playback.shuffle,
        onPressed: playback.current == null ? null : playback.toggleShuffle,
        tooltip: 'Shuffle',
        icon: const Icon(Icons.shuffle),
        selectedIcon: Icon(
          Icons.shuffle_on,
          color: Theme.of(context).colorScheme.primary,
        ),
      ),
      IconButton(
        onPressed: playback.current == null ? null : playback.previous,
        tooltip: 'Previous track',
        icon: const Icon(Icons.skip_previous_rounded),
      ),
      _playButton(playback),
      IconButton(
        onPressed: playback.current == null ? null : playback.next,
        tooltip: 'Next track',
        icon: const Icon(Icons.skip_next_rounded),
      ),
      IconButton(
        onPressed: playback.current == null ? null : playback.cycleRepeat,
        tooltip: 'Repeat',
        icon: Icon(
          playback.repeat == mpv.PlaylistMode.single
              ? Icons.repeat_one
              : Icons.repeat,
          color: playback.repeat == mpv.PlaylistMode.none
              ? null
              : Theme.of(context).colorScheme.primary,
        ),
      ),
    ],
  );
}

class VolumeControl extends StatelessWidget {
  const VolumeControl({required this.playback, super.key});
  final MusicPlayback playback;

  @override
  Widget build(BuildContext context) => SizedBox(
    width: 108,
    child: StreamBuilder(
      stream: playback.player.stream.volume,
      initialData: playback.player.state.volume,
      builder: (_, snapshot) => Slider(
        value: (snapshot.data ?? 100).clamp(0, 100).toDouble(),
        max: 100,
        label: '${(snapshot.data ?? 100).round()}%',
        semanticFormatterCallback: (value) => 'Volume ${value.round()} percent',
        onChanged: playback.player.setVolume,
      ),
    ),
  );
}

class _CompactProgress extends StatelessWidget {
  const _CompactProgress({required this.playback});
  final MusicPlayback playback;

  @override
  Widget build(BuildContext context) => StreamBuilder(
    stream: playback.player.stream.position,
    builder: (_, snapshot) {
      final elapsed = snapshot.data?.inMilliseconds ?? 0;
      final total = playback.player.state.duration.inMilliseconds;
      return LinearProgressIndicator(
        value: total > 0 ? (elapsed / total).clamp(0, 1) : 0,
        minHeight: 2,
      );
    },
  );
}

class PositionBar extends StatefulWidget {
  const PositionBar({required this.playback, super.key});
  final MusicPlayback playback;

  @override
  State<PositionBar> createState() => _PositionBarState();
}

class _PositionBarState extends State<PositionBar> {
  double? dragging;

  String _clock(int seconds) =>
      '${seconds ~/ 60}:${(seconds % 60).toString().padLeft(2, '0')}';

  @override
  Widget build(BuildContext context) {
    final player = widget.playback.player;
    return StreamBuilder(
      stream: player.stream.position,
      initialData: player.state.position,
      builder: (context, snapshot) {
        final total = player.state.duration.inMilliseconds;
        final position =
            dragging ?? (snapshot.data?.inMilliseconds ?? 0).toDouble();
        return Row(
          children: [
            Text(
              _clock(position.round() ~/ 1000),
              style: Theme.of(context).textTheme.labelSmall,
            ),
            Expanded(
              child: Semantics(
                label: 'Playback position',
                child: Slider(
                  value: total > 0 ? position.clamp(0, total).toDouble() : 0,
                  max: total > 0 ? total.toDouble() : 1,
                  onChanged: total <= 0
                      ? null
                      : (value) => setState(() => dragging = value),
                  onChangeEnd: (value) {
                    setState(() => dragging = null);
                    unawaited(
                      widget.playback.seek(
                        Duration(milliseconds: value.round()),
                      ),
                    );
                  },
                ),
              ),
            ),
            Text(
              _clock(total ~/ 1000),
              style: Theme.of(context).textTheme.labelSmall,
            ),
          ],
        );
      },
    );
  }
}

class QueuePanel extends StatelessWidget {
  const QueuePanel({
    required this.playback,
    required this.save,
    required this.restore,
    super.key,
  });
  final MusicPlayback playback;
  final VoidCallback save;
  final VoidCallback restore;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: playback,
    builder: (context, _) => Material(
      color: Theme.of(context).colorScheme.surfaceContainerLow,
      child: Column(
        children: [
          ListTile(
            title: const Text('Queue'),
            trailing: PopupMenuButton<bool>(
              tooltip: 'Queue sync',
              onSelected: (value) => value ? save() : restore(),
              itemBuilder: (_) => const [
                PopupMenuItem(value: true, child: Text('Save to server')),
                PopupMenuItem(value: false, child: Text('Load from server')),
              ],
            ),
          ),
          if (playback.queue.isEmpty)
            const Expanded(child: Center(child: Text('The queue is empty.')))
          else
            Expanded(
              child: ReorderableListView.builder(
                itemCount: playback.queue.length,
                buildDefaultDragHandles: false,
                onReorder: (from, to) =>
                    unawaited(playback.reorder(from, to > from ? to - 1 : to)),
                itemBuilder: (_, index) {
                  final track = playback.queue[index];
                  return ListTile(
                    key: ValueKey('${track.id}/$index'),
                    selected: index == playback.index,
                    leading: ReorderableDragStartListener(
                      index: index,
                      child: const Icon(Icons.drag_handle),
                    ),
                    title: Text(
                      track.title,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                    subtitle: Text(
                      track.displayArtist,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                    onTap: () => playback.jump(index),
                    trailing: IconButton(
                      tooltip: 'Remove from queue',
                      onPressed: () => playback.removeAt(index),
                      icon: const Icon(Icons.close, size: 18),
                    ),
                  );
                },
              ),
            ),
        ],
      ),
    ),
  );
}

class NowPlaying extends StatefulWidget {
  const NowPlaying({
    required this.services,
    required this.onSimilar,
    required this.onFavourite,
    required this.isFavourite,
    required this.onAddToPlaylist,
    required this.onQueue,
    super.key,
  });
  final ClientServices services;
  final ValueChanged<Track> onSimilar;
  final Future<void> Function(Track track) onFavourite;
  final bool Function(Track track) isFavourite;
  final ValueChanged<Track> onAddToPlaylist;
  final VoidCallback onQueue;

  @override
  State<NowPlaying> createState() => _NowPlayingState();
}

class _NowPlayingState extends State<NowPlaying> {
  var section = 0;
  int? activeTrack;
  Future<SyncedLyrics>? lyrics;
  Future<Color?>? accent;

  Future<Color?> _accent(Track track) async {
    final bytes = await TrackArtwork.bytes(widget.services.api, track);
    if (bytes.isEmpty) return null;
    try {
      final codec = await ui.instantiateImageCodec(
        bytes,
        targetWidth: 16,
        targetHeight: 16,
      );
      try {
        final frame = await codec.getNextFrame();
        try {
          final rgba = await frame.image.toByteData();
          if (rgba == null) return null;
          var red = 0;
          var green = 0;
          var blue = 0;
          var count = 0;
          for (var i = 0; i < rgba.lengthInBytes; i += 4) {
            final alpha = rgba.getUint8(i + 3);
            if (alpha < 200) continue;
            red += rgba.getUint8(i);
            green += rgba.getUint8(i + 1);
            blue += rgba.getUint8(i + 2);
            count++;
          }
          return count == 0
              ? null
              : Color.fromARGB(
                  255,
                  red ~/ count,
                  green ~/ count,
                  blue ~/ count,
                );
        } finally {
          frame.image.dispose();
        }
      } finally {
        codec.dispose();
      }
    } on Exception {
      return null;
    }
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: widget.services.playback,
    builder: (context, _) {
      final playback = widget.services.playback;
      final track = playback.current;
      if (track == null) {
        return Scaffold(
          appBar: AppBar(),
          body: const Center(child: Text('Nothing is playing.')),
        );
      }
      if (activeTrack != track.id) {
        activeTrack = track.id;
        lyrics = null;
        accent = track.artwork ? _accent(track) : null;
      }
      if (section == 1 && lyrics == null) {
        lyrics = widget.services.api
            .json('GET', '/lyrics/${track.id}')
            .then((value) => SyncedLyrics(value['text'] as String? ?? ''));
      }
      final colors = Theme.of(context).colorScheme;
      return FutureBuilder(
        future: accent,
        builder: (context, snapshot) => Scaffold(
          backgroundColor: Color.alphaBlend(
            (snapshot.data ?? colors.primary).withAlpha(38),
            colors.surface,
          ),
          appBar: AppBar(
            title: const Text('Now playing'),
            backgroundColor: Colors.transparent,
          ),
          body: LayoutBuilder(
            builder: (context, layout) => SingleChildScrollView(
              padding: const EdgeInsets.fromLTRB(20, 8, 20, 32),
              child: Center(
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 520),
                  child: Column(
                    children: [
                      TrackArtwork(
                        api: widget.services.api,
                        track: track,
                        size: (layout.maxWidth - 40).clamp(160, 345).toDouble(),
                      ),
                      const SizedBox(height: 18),
                      Text(
                        track.title,
                        style: Theme.of(context).textTheme.headlineSmall,
                        textAlign: TextAlign.center,
                      ),
                      Text(track.info, textAlign: TextAlign.center),
                      if (playback.error != null)
                        Padding(
                          padding: const EdgeInsets.only(top: 8),
                          child: Text(
                            playback.error!,
                            textAlign: TextAlign.center,
                            style: TextStyle(color: colors.error),
                          ),
                        ),
                      const SizedBox(height: 12),
                      PositionBar(playback: playback),
                      PlaybackControls(playback: playback),
                      Wrap(
                        alignment: WrapAlignment.center,
                        spacing: 2,
                        children: [
                          IconButton(
                            icon: Icon(
                              widget.isFavourite(track)
                                  ? Icons.favorite
                                  : Icons.favorite_border,
                            ),
                            tooltip: 'Favourite',
                            onPressed: () async {
                              await widget.onFavourite(track);
                              if (mounted) setState(() {});
                            },
                          ),
                          IconButton(
                            icon: const Icon(Icons.queue_music),
                            tooltip: 'Queue',
                            onPressed: widget.onQueue,
                          ),
                          IconButton(
                            icon: const Icon(Icons.playlist_add),
                            tooltip: 'Add to playlist',
                            onPressed: () => widget.onAddToPlaylist(track),
                          ),
                          IconButton(
                            icon: const Icon(Icons.radio),
                            tooltip: 'Song radio',
                            onPressed: () {
                              Navigator.pop(context);
                              widget.onSimilar(track);
                            },
                          ),
                          VolumeControl(playback: playback),
                        ],
                      ),
                      SwitchListTile(
                        title: const Text('Continue with similar music'),
                        value: playback.autoplay,
                        onChanged: (_) => playback.toggleAutoplay(),
                      ),
                      SegmentedButton<int>(
                        segments: const [
                          ButtonSegment(value: 0, label: Text('Audio')),
                          ButtonSegment(value: 1, label: Text('Lyrics')),
                        ],
                        selected: {section},
                        onSelectionChanged: (selection) =>
                            setState(() => section = selection.single),
                      ),
                      const SizedBox(height: 12),
                      if (section == 0)
                        _audioInfo(playback, track)
                      else
                        _lyrics(playback),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ),
      );
    },
  );

  Widget _audioInfo(MusicPlayback playback, Track track) => Column(
    children: [
      ListTile(
        title: const Text('Source'),
        subtitle: Text(
          [
            playback.isLocal ? 'Offline original' : 'Musicano library',
            if (track.format.isNotEmpty) track.format.toUpperCase(),
            if (track.sampleRate > 0) '${track.sampleRate} Hz',
            if (track.bitDepth > 0) '${track.bitDepth}-bit',
            if (track.bitrate > 0) '${(track.bitrate / 1000).round()} kbps',
          ].join(' · '),
        ),
      ),
      StreamBuilder(
        stream: playback.player.stream.audioParams,
        initialData: playback.player.state.audioParams,
        builder: (_, snapshot) => ListTile(
          title: const Text('Decoder output'),
          subtitle: Text(
            [
              if (snapshot.data?.format case final String format) format,
              if (snapshot.data?.sampleRate case final int sample) '$sample Hz',
              if (snapshot.data?.channelCount case final int count)
                '$count channels',
            ].join(' · ').emptyAs('Awaiting decoder information'),
          ),
        ),
      ),
      StreamBuilder(
        stream: playback.player.stream.audioDevices,
        initialData: playback.player.state.audioDevices,
        builder: (_, snapshot) {
          final devices = snapshot.data ?? [];
          final active = playback.player.state.audioDevice;
          return ListTile(
            title: const Text('Output device'),
            subtitle: Text(active.description),
            trailing: devices.isEmpty
                ? null
                : PopupMenuButton<mpv.AudioDevice>(
                    tooltip: 'Select audio output',
                    onSelected: playback.player.setAudioDevice,
                    itemBuilder: (_) => [
                      for (final device in devices)
                        PopupMenuItem(
                          value: device,
                          child: Text(device.description),
                        ),
                    ],
                  ),
          );
        },
      ),
      if (Platform.isWindows)
        SwitchListTile(
          title: const Text('Request WASAPI exclusive output'),
          subtitle: const Text(
            'Applies when the audio endpoint opens. Hardware verification is unavailable.',
          ),
          value: playback.showExclusive,
          onChanged: playback.setExclusive,
        ),
      const ListTile(
        title: Text('Hardware output'),
        subtitle: Text(
          'Hardware sample rate, resampling and exclusive status are unavailable.',
        ),
      ),
    ],
  );

  Widget _lyrics(MusicPlayback playback) => FutureBuilder(
    future: lyrics,
    builder: (context, snapshot) {
      if (snapshot.hasError) return const Text('Lyrics are unavailable.');
      final value = snapshot.data;
      if (value == null) return const CircularProgressIndicator();
      if (value.lines.isEmpty) {
        return SelectableText(value.text.emptyAs('No lyrics are available.'));
      }
      return StreamBuilder(
        stream: playback.player.stream.position,
        initialData: playback.player.state.position,
        builder: (context, position) {
          final active = value.activeLine(position.data ?? Duration.zero);
          final first = (active - 2).clamp(0, value.lines.length - 1);
          final end = (first + 6).clamp(0, value.lines.length);
          final theme = Theme.of(context);
          return Column(
            children: [
              for (var index = first; index < end; index++)
                TextButton(
                  onPressed: () => playback.seek(value.lines[index].$1),
                  child: Text(
                    value.lines[index].$2,
                    textAlign: TextAlign.center,
                    style: index == active
                        ? theme.textTheme.titleLarge?.copyWith(
                            color: theme.colorScheme.primary,
                          )
                        : theme.textTheme.bodyLarge,
                  ),
                ),
            ],
          );
        },
      );
    },
  );
}

extension on String {
  String emptyAs(String replacement) => isEmpty ? replacement : this;
}
