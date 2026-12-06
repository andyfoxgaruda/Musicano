import 'dart:async';
import 'dart:io';
import 'dart:math';

import 'package:audio_service/audio_service.dart';
import 'package:audio_session/audio_session.dart' as focus;
import 'package:flutter/foundation.dart';
import 'package:media_kit/media_kit.dart' as mpv;
import 'package:path/path.dart' as paths;

import 'cache.dart';
import 'models.dart';
import 'musicano_api.dart';
import 'windows_session.dart';

String randomID() {
  final random = Random.secure();
  return List.generate(
    24,
    (_) => random.nextInt(256).toRadixString(16).padLeft(2, '0'),
  ).join();
}

class PlaybackRelay {
  PlaybackRelay(this.api);
  final MusicanoApi api;
  HttpServer? _server;
  String _accessPath = randomID();

  Future<void> start() async {
    _server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    _server!.listen(_serve);
  }

  Uri track(int id) => Uri(
    scheme: 'http',
    host: '127.0.0.1',
    port: _server!.port,
    path: '/$_accessPath/tracks/$id',
  );

  void rotate() => _accessPath = randomID();

  Future<void> _serve(HttpRequest incoming) async {
    final path = incoming.uri.pathSegments;
    final id = path.length == 3 ? int.tryParse(path.last) : null;
    final response = incoming.response;
    if (id == null ||
        path[0] != _accessPath ||
        path[1] != 'tracks' ||
        (incoming.method != 'GET' && incoming.method != 'HEAD')) {
      response.statusCode = 404;
      await response.close();
      return;
    }
    try {
      final upstream = await api.request(
        incoming.method,
        '/tracks/$id/stream',
        headers: {
          'Accept-Encoding': 'identity',
          for (final name in ['Range', 'If-Range'])
            if (incoming.headers.value(name) case final String value)
              name: value,
        },
      );
      response.statusCode = upstream.statusCode;
      for (final name in [
        'content-type',
        'content-length',
        'content-range',
        'accept-ranges',
        'etag',
        'last-modified',
      ]) {
        if (upstream.headers[name] case final String value) {
          response.headers.set(name, value);
        }
      }
      if (incoming.method == 'GET') {
        await response.addStream(
          upstream.stream.timeout(const Duration(seconds: 30)),
        );
      } else {
        await upstream.stream.drain<void>();
      }
    } on Exception {
      try {
        response.statusCode = 503;
      } on StateError {
        // Headers were already sent before the upstream read failed.
      }
    } finally {
      try {
        await response.close();
      } on Exception {
        // The decoder can cancel a transfer when a seek supersedes it.
      }
    }
  }
}

class MusicPlayback extends ChangeNotifier {
  MusicPlayback(this.api, this.cache)
    : relay = PlaybackRelay(api),
      player = mpv.Player(
        configuration: const mpv.PlayerConfiguration(title: 'Musicano'),
      );

  final MusicanoApi api;
  final LocalCache cache;
  final PlaybackRelay relay;
  final mpv.Player player;
  final _catalogue = <int, Track>{};
  final _offline = <int>{};
  List<Track> queue = [];
  Track? current;
  int index = 0;
  String origin = 'manual';
  String _nextOrigin = 'automatic';
  String? error;
  bool autoplay = false;
  bool shuffle = false;
  bool showExclusive = false;
  bool _flushing = false;
  bool _resumeOnFocus = false;
  bool _reportedStart = false;
  int _progressSeconds = 0;
  mpv.PlaylistMode repeat = mpv.PlaylistMode.none;
  MusicSession? _session;
  focus.AudioSession? _focus;

  bool get isPlaying => player.state.playing;
  bool get isLocal => current != null && _offline.contains(current!.id);

  Future<void> initialize() async {
    await relay.start();
    final native = player.platform;
    if (Platform.isWindows && native is mpv.NativePlayer) {
      await native.setProperty('ao', 'wasapi');
      await native.setProperty('gapless-audio', 'weak');
      await connectWindowsSession(this);
    }
    if (Platform.isAndroid) {
      final session = await focus.AudioSession.instance;
      await session.configure(const focus.AudioSessionConfiguration.music());
      _focus = session;
      session.becomingNoisyEventStream.listen((_) => unawaited(player.pause()));
      session.interruptionEventStream.listen((event) {
        if (event.begin) {
          _resumeOnFocus =
              isPlaying && event.type != focus.AudioInterruptionType.unknown;
          if (isPlaying) unawaited(player.pause());
        } else if (_resumeOnFocus) {
          _resumeOnFocus = false;
          unawaited(play());
        }
      });
      _session = await AudioService.init<MusicSession>(
        builder: () => MusicSession(this),
        config: const AudioServiceConfig(
          androidNotificationChannelId: 'org.musicano.client.playback',
          androidNotificationChannelName: 'Musicano playback',
          androidStopForegroundOnPause: false,
        ),
      );
    }
    player.stream.playlist.listen(_playlistChanged);
    player.stream.position.listen(_positionChanged);
    player.stream.playing.listen((playing) {
      if (playing) _startCurrent();
      _session?.publishState();
      notifyListeners();
    });
    player.stream.buffering.listen((_) => _session?.publishState());
    player.stream.error.listen((_) {
      error =
          'Playback interrupted. Check your server connection and try Play again.';
      notifyListeners();
    });
    player.stream.completed.listen((completed) {
      if (completed) unawaited(_completePlaylist());
    });
  }

  MediaItem item(Track track) => MediaItem(
    id: track.id.toString(),
    title: track.title,
    artist: track.artist,
    album: track.album,
    duration: track.durationMs > 0
        ? Duration(milliseconds: track.durationMs)
        : null,
  );

  Future<mpv.Media> _media(Track track) async {
    final scope = api.profile?.scope;
    final local = scope == null
        ? null
        : await cache.verifiedDownload(scope, track);
    _catalogue[track.id] = track;
    if (local != null) {
      _offline.add(track.id);
    } else {
      _offline.remove(track.id);
    }
    return mpv.Media(
      (local?.uri ?? relay.track(track.id)).toString(),
      extras: {'track_id': track.id},
    );
  }

  Future<void> playTracks(
    List<Track> tracks, {
    int initialIndex = 0,
    String selection = 'manual',
    bool start = true,
  }) async {
    if (tracks.isEmpty) return;
    error = null;
    final media = <mpv.Media>[];
    for (final track in tracks) {
      media.add(await _media(track));
    }
    _nextOrigin = selection;
    current = null;
    final active = !start || await _focus?.setActive(true) != false;
    await player.open(
      mpv.Playlist(media, index: initialIndex),
      play: start && active,
    );
    _playlistChanged(player.state.playlist);
  }

  Future<void> enqueue(Track track, {bool next = false}) async {
    await player.add(await _media(track));
    if (next && queue.length > 1 && index + 1 < queue.length - 1) {
      await player.move(queue.length - 1, index + 1);
    }
  }

  Future<void> reorder(int from, int to) => player.move(from, to);
  Future<void> removeAt(int index) => player.remove(index);

  Future<void> play() async {
    if (current == null) return;
    if (await _focus?.setActive(true) == false) return;
    if (error != null) {
      final prior = player.state.position;
      await playTracks(queue, initialIndex: index, selection: origin);
      if (prior > Duration.zero) await player.seek(prior);
      return;
    }
    await player.play();
  }

  Future<void> toggle() async {
    if (isPlaying) {
      await player.pause();
    } else {
      await play();
    }
  }

  Future<void> seek(Duration value) async {
    final track = current;
    if (track != null) unawaited(_event(track, 'seek', value));
    await player.seek(value);
    _session?.publishState();
  }

  Future<void> next() async {
    final track = current;
    if (track != null && index < queue.length - 1) {
      unawaited(_event(track, 'skip', player.state.position));
      _nextOrigin = 'manual';
      await player.next();
    } else if (track != null && autoplay) {
      unawaited(_event(track, 'skip', player.state.position));
      await _extend(track);
    }
  }

  Future<void> previous() async {
    if (player.state.position > const Duration(seconds: 3)) {
      await seek(Duration.zero);
    } else {
      _nextOrigin = 'manual';
      await player.previous();
    }
  }

  Future<void> jump(int value) async {
    _nextOrigin = 'manual';
    await player.jump(value);
  }

  Future<void> cycleRepeat() async {
    final modes = mpv.PlaylistMode.values;
    repeat = modes[(modes.indexOf(repeat) + 1) % modes.length];
    await player.setPlaylistMode(repeat);
    notifyListeners();
  }

  Future<void> toggleShuffle() async {
    shuffle = !shuffle;
    await player.setShuffle(shuffle);
    notifyListeners();
  }

  void toggleAutoplay() {
    autoplay = !autoplay;
    notifyListeners();
  }

  Future<void> setExclusive(bool enabled) async {
    final native = player.platform;
    if (!Platform.isWindows || native is! mpv.NativePlayer) return;
    await native.setProperty('audio-exclusive', enabled ? 'yes' : 'no');
    showExclusive = enabled;
    notifyListeners();
  }

  Future<void> clear() async {
    autoplay = false;
    await player.stop();
    await _focus?.setActive(false);
    _catalogue.clear();
    _offline.clear();
    relay.rotate();
    queue = [];
    current = null;
    index = 0;
    error = null;
    _session?.clearTrack();
    _session?.queue.add([]);
    _session?.publishState();
    notifyListeners();
  }

  void _playlistChanged(mpv.Playlist value) {
    queue = value.medias
        .map((media) => _catalogue[media.extras?['track_id']])
        .whereType<Track>()
        .toList();
    if (value.index < 0 || value.index >= queue.length) {
      current = null;
      notifyListeners();
      return;
    }
    final track = queue[value.index];
    final changed = current?.id != track.id;
    if (changed || value.index != index) {
      final previous = current;
      if (previous != null &&
          player.state.position.inSeconds >= 0 &&
          _lastPosition > Duration.zero &&
          _lastDuration > Duration.zero &&
          _lastPosition >= _lastDuration - const Duration(seconds: 2)) {
        unawaited(_event(previous, 'complete', _lastDuration));
      }
      current = track;
      index = value.index;
      error = null;
      origin = _nextOrigin;
      _nextOrigin = 'automatic';
      _reportedStart = false;
      _progressSeconds = 0;
      if (isPlaying) _startCurrent();
    }
    if (changed) unawaited(_session?.publishTrack(track));
    _session?.queue.add(queue.map(item).toList());
    _session?.publishState();
    notifyListeners();
  }

  void _startCurrent() {
    final track = current;
    if (track == null || _reportedStart) return;
    _reportedStart = true;
    final kind = switch (origin) {
      'recommendation' => 'recommendation_acceptance',
      'manual' => 'manual_selection',
      _ => 'automatic_playback',
    };
    unawaited(_event(track, kind, Duration.zero));
    unawaited(_event(track, 'start', player.state.position));
  }

  Duration _lastPosition = Duration.zero;
  Duration _lastDuration = Duration.zero;

  void _positionChanged(Duration position) {
    _lastPosition = position;
    _lastDuration = player.state.duration;
    final track = current;
    final seconds = position.inSeconds;
    if (track != null &&
        isPlaying &&
        (seconds - _progressSeconds).abs() >= 30) {
      _progressSeconds = seconds;
      unawaited(_event(track, 'progress', position));
    }
  }

  Future<void> _completePlaylist() async {
    final track = current;
    if (track == null) return;
    await _event(track, 'complete', player.state.duration);
    if (autoplay) await _extend(track);
  }

  Future<void> _extend(Track track) async {
    try {
      final candidates = await api.tracks(
        '/recommendations',
        query: {'seed': track.id.toString(), 'limit': '25'},
      );
      final known = queue.map((entry) => entry.id).toSet();
      final next = candidates
          .where((entry) => !known.contains(entry.id))
          .toList();
      if (next.isEmpty || current?.id != track.id) return;
      await playTracks(next, selection: 'automatic');
    } on Exception {
      error =
          'Could not continue autoplay. Reconnect to load more recommendations.';
      notifyListeners();
    }
  }

  Future<void> _event(Track track, String type, Duration position) async {
    final scope = api.profile?.scope;
    if (scope == null) return;
    try {
      await cache.record(scope, {
        'event_id': randomID(),
        'track_id': track.id,
        'origin': origin,
        'occurred_at': DateTime.now().millisecondsSinceEpoch ~/ 1000,
        'source': 'local',
        'type': type,
        'position_ms': max(0, position.inMilliseconds),
      });
    } on Exception {
      return;
    }
    unawaited(flushHistory());
  }

  Future<void> flushHistory() async {
    final scope = api.profile?.scope;
    if (scope == null || _flushing) return;
    _flushing = true;
    try {
      await cache.syncEvents(scope, api);
    } on Exception {
      // Events remain queued while the server is unreachable.
    } finally {
      _flushing = false;
    }
  }
}

class MusicSession extends BaseAudioHandler with QueueHandler, SeekHandler {
  MusicSession(this.playback);

  final MusicPlayback playback;
  int _artRevision = 0;
  File? _currentArt;

  Future<void> publishTrack(Track track) async {
    final token = ++_artRevision;
    final item = playback.item(track);
    mediaItem.add(item);
    await _removePreviousArt();
    if (!track.artwork || token != _artRevision) return;
    try {
      final bytes = await playback.api.artwork(track.id);
      if (bytes.isEmpty || token != _artRevision) return;
      final cacheDir = Directory(
        paths.join(playback.cache.directory.path, 'session-art'),
      );
      await cacheDir.create(recursive: true);
      final file = File(paths.join(cacheDir.path, '${randomID()}.image'));
      await file.writeAsBytes(bytes);
      if (token != _artRevision) {
        await file.delete();
        return;
      }
      _currentArt = file;
      mediaItem.add(item.copyWith(artUri: file.uri));
    } on Exception {
      // Media controls remain usable when artwork cannot be fetched or saved.
    }
  }

  void clearTrack() {
    _artRevision++;
    mediaItem.add(null);
    unawaited(_removePreviousArt());
  }

  Future<void> _removePreviousArt() async {
    final old = _currentArt;
    _currentArt = null;
    try {
      if (old != null && await old.exists()) await old.delete();
    } on FileSystemException {
      // Artwork files are temporary.
    }
  }

  void publishState() {
    final state = playback.player.state;
    playbackState.add(
      PlaybackState(
        controls: [
          MediaControl.skipToPrevious,
          state.playing ? MediaControl.pause : MediaControl.play,
          MediaControl.skipToNext,
        ],
        androidCompactActionIndices: const [0, 1, 2],
        systemActions: const {MediaAction.seek},
        processingState: playback.current == null
            ? AudioProcessingState.idle
            : state.buffering
            ? AudioProcessingState.buffering
            : AudioProcessingState.ready,
        playing: state.playing,
        updatePosition: state.position,
        bufferedPosition: state.buffer,
        queueIndex: playback.index,
      ),
    );
  }

  @override
  Future<void> play() => playback.play();

  @override
  Future<void> pause() => playback.player.pause();

  @override
  Future<void> stop() => playback.clear();

  @override
  Future<void> seek(Duration position) => playback.seek(position);

  @override
  Future<void> skipToNext() => playback.next();

  @override
  Future<void> skipToPrevious() => playback.previous();

  @override
  Future<void> skipToQueueItem(int index) => playback.jump(index);
}
