import 'dart:async';

import 'package:smtc_windows/smtc_windows.dart';

import 'playback.dart';

Future<void> connectWindowsSession(MusicPlayback playback) async {
  try {
    await SMTCWindows.initialize();
    final controls = SMTCWindows(
      enabled: false,
      config: const SMTCConfig(
        playEnabled: true,
        pauseEnabled: true,
        nextEnabled: true,
        prevEnabled: true,
        stopEnabled: true,
        fastForwardEnabled: false,
        rewindEnabled: false,
      ),
    );
    controls.buttonPressStream.listen((event) {
      switch (event) {
        case PressedButton.play:
          unawaited(playback.play());
        case PressedButton.pause:
          unawaited(playback.player.pause());
        case PressedButton.next:
          unawaited(playback.next());
        case PressedButton.previous:
          unawaited(playback.previous());
        case PressedButton.stop:
          unawaited(playback.clear());
        default:
          break;
      }
    });
    int? publishedId;
    PlaybackStatus? publishedState;
    var revision = 0;
    Future<void> publish() async {
      final token = ++revision;
      final track = playback.current;
      final status = track == null
          ? PlaybackStatus.closed
          : playback.isPlaying
          ? PlaybackStatus.playing
          : PlaybackStatus.paused;
      try {
        if (track == null) {
          if (publishedId != null) await controls.disableSmtc();
        } else if (track.id != publishedId) {
          await controls.updateMetadata(
            MusicMetadata(
              title: track.title,
              album: track.album,
              artist: track.artist,
            ),
          );
          if (revision != token) return;
          await controls.enableSmtc();
        }
        if (revision != token) return;
        publishedId = track?.id;
        if (status != publishedState) {
          await controls.setPlaybackStatus(status);
          if (revision == token) publishedState = status;
        }
      } on Exception {
        // Playback remains available if Windows media controls are unavailable.
      }
    }

    playback.addListener(() => unawaited(publish()));
  } on Object {
    // A missing media integration must not prevent playback on Windows.
  }
}
