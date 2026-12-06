import 'dart:async';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter/foundation.dart';

import 'cache.dart';
import 'models.dart';
import 'musicano_api.dart';

class DownloadProgress {
  const DownloadProgress(
    this.received,
    this.total, {
    this.running = true,
    this.error,
  });
  final int received;
  final int total;
  final bool running;
  final String? error;

  double? get fraction => total <= 0 ? null : (received / total).clamp(0, 1);
}

class Downloads extends ChangeNotifier {
  Downloads(this.cache, this.api);

  final LocalCache cache;
  final MusicanoApi api;
  final progress = <int, DownloadProgress>{};
  final _pause = <int>{};

  Future<void> remove(Track track) async {
    final scope = api.profile?.scope;
    if (scope == null || progress[track.id]?.running == true) return;
    await cache.removeDownload(scope, track.id);
    progress.remove(track.id);
    notifyListeners();
  }

  void pause(int id) => _pause.add(id);

  void pauseAll() {
    _pause.addAll(
      progress.entries
          .where((entry) => entry.value.running)
          .map((entry) => entry.key),
    );
  }

  Future<void> start(Track track) async {
    if (progress[track.id]?.running == true) return;
    if (progress.values.any((value) => value.running)) {
      _update(
        track.id,
        const DownloadProgress(
          0,
          0,
          running: false,
          error: 'Another download is already active.',
        ),
      );
      return;
    }
    final scope = api.profile?.scope;
    if (scope == null) return;
    _pause.remove(track.id);
    _update(track.id, const DownloadProgress(0, 0));
    var received = 0;
    var total = 0;
    try {
      await cache.remember(scope, [track]);
      final verified = await cache.verifiedDownload(scope, track);
      if (verified != null) {
        final length = await verified.length();
        _update(track.id, DownloadProgress(length, length, running: false));
        return;
      }
      final file = cache.downloadFile(scope, track.id, track.format);
      await file.parent.create(recursive: true);
      final partial = File('${file.path}.partial');
      final old = await cache.downloadRecord(scope, track.id);
      final validator = old?['validator'] as String?;
      final offset = validator != null && await partial.exists()
          ? await partial.length()
          : 0;
      final response = await api.request(
        'GET',
        '/tracks/${track.id}/download',
        headers: {
          'Accept-Encoding': 'identity',
          if (offset > 0) 'Range': 'bytes=$offset-',
          if (offset > 0) 'If-Range': validator!,
        },
      );
      final append = response.statusCode == 206 && offset > 0;
      if (response.statusCode != 200 && !append) {
        await response.stream.drain<void>();
        if (response.statusCode == 416 && await partial.exists()) {
          await partial.delete();
        }
        throw ApiException(
          response.statusCode,
          'Download unavailable (${response.statusCode}).',
        );
      }
      final length = response.contentLength;
      if (length == null || length <= 0) {
        await response.stream.drain<void>();
        throw const FormatException('Download size is unavailable.');
      }
      if (append) {
        final range = RegExp(
          r'^bytes (\d+)-(\d+)/(\d+)$',
        ).firstMatch(response.headers['content-range'] ?? '');
        if (range == null ||
            int.parse(range.group(1)!) != offset ||
            int.parse(range.group(2)!) != offset + length - 1 ||
            int.parse(range.group(3)!) != offset + length) {
          await response.stream.drain<void>();
          throw const FormatException(
            'The server returned an invalid download range.',
          );
        }
      }
      received = append ? offset : 0;
      total = received + length;
      final storageLimit =
          int.tryParse(await cache.setting('download_limit_mib') ?? '') ?? 0;
      if (storageLimit > 0 &&
          await cache.reservedDownloadBytes(scope, track.id) + total >
              storageLimit * 1024 * 1024) {
        await response.stream.listen((_) {}).cancel();
        throw const FormatException(
          'This download would exceed the storage limit.',
        );
      }
      final tag = response.headers['etag'] ?? (append ? validator : null);
      final nextValidator = tag != null && !tag.startsWith('W/') ? tag : null;
      if (append && nextValidator != validator) {
        await response.stream.drain<void>();
        if (await partial.exists()) await partial.delete();
        throw const FormatException(
          'The server changed the download while it was paused.',
        );
      }
      await cache.saveDownload(scope, track.id, file, total, nextValidator);
      final sink = await partial.open(
        mode: append ? FileMode.append : FileMode.write,
      );
      final stopwatch = Stopwatch()..start();
      try {
        await for (final chunk in response.stream.timeout(
          const Duration(seconds: 30),
        )) {
          if (_pause.contains(track.id) || api.profile?.scope != scope) break;
          received += chunk.length;
          if (received > total) {
            throw const FormatException(
              'Download exceeds the advertised size.',
            );
          }
          await sink.writeFrom(chunk);
          if (stopwatch.elapsedMilliseconds >= 100) {
            _update(track.id, DownloadProgress(received, total));
            stopwatch.reset();
          }
        }
      } finally {
        await sink.close();
      }
      if (received == total) {
        final checksum = (await sha256.bind(partial.openRead()).first)
            .toString();
        final serverDigest = RegExp(
          r'^"([a-fA-F0-9]{64})"$',
        ).firstMatch(nextValidator ?? '')?.group(1);
        if (serverDigest != null && serverDigest.toLowerCase() != checksum) {
          await partial.delete();
          throw const FormatException(
            'The downloaded file failed the server checksum.',
          );
        }
        await partial.rename(file.path);
        await cache.saveDownload(
          scope,
          track.id,
          file,
          total,
          nextValidator,
          checksum: checksum,
          ready: true,
        );
      } else if (!_pause.contains(track.id) && api.profile?.scope == scope) {
        throw const FormatException(
          'The download ended before the expected size.',
        );
      }
      _update(track.id, DownloadProgress(received, total, running: false));
    } on Exception catch (error) {
      _update(
        track.id,
        DownloadProgress(
          received,
          total,
          running: false,
          error: error.toString(),
        ),
      );
    }
  }

  void _update(int id, DownloadProgress state) {
    progress[id] = state;
    notifyListeners();
  }
}
