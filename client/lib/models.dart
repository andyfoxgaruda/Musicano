typedef Json = Map<String, dynamic>;

class Track {
  const Track({
    required this.id,
    required this.title,
    required this.artist,
    required this.album,
    this.genre = '',
    this.format = '',
    this.durationMs = 0,
    this.sampleRate = 0,
    this.bitDepth = 0,
    this.bitrate = 0,
    this.artwork = false,
    this.reason = '',
  });

  factory Track.fromJson(Json json) => Track(
    id: (json['id'] as num).toInt(),
    title: json['title'] as String? ?? '',
    artist: json['artist'] as String? ?? '',
    album: json['album'] as String? ?? '',
    genre: json['genre'] as String? ?? '',
    format: json['format'] as String? ?? '',
    durationMs: (json['duration_ms'] as num?)?.toInt() ?? 0,
    sampleRate: (json['sample_rate'] as num?)?.toInt() ?? 0,
    bitDepth: (json['bit_depth'] as num?)?.toInt() ?? 0,
    bitrate: (json['bitrate'] as num?)?.toInt() ?? 0,
    artwork: json['artwork'] as bool? ?? false,
    reason: json['reason'] as String? ?? '',
  );

  final int id;
  final String title;
  final String artist;
  final String album;
  final String genre;
  final String format;
  final int durationMs;
  final int sampleRate;
  final int bitDepth;
  final int bitrate;
  final bool artwork;
  final String reason;

  String get displayArtist => artist.isEmpty ? 'Unknown artist' : artist;
  String get info =>
      [displayArtist, album].where((s) => s.isNotEmpty).join(' · ');

  Json toJson() => {
    'id': id,
    'title': title,
    'artist': artist,
    'album': album,
    'genre': genre,
    'format': format,
    'duration_ms': durationMs,
    'sample_rate': sampleRate,
    'bit_depth': bitDepth,
    'bitrate': bitrate,
    'artwork': artwork,
    'reason': reason,
  };
}

class ServerProfile {
  const ServerProfile({
    required this.id,
    required this.name,
    required this.username,
    this.lan,
    this.remote,
    this.insecureLan = false,
  });

  factory ServerProfile.fromJson(Json json) => ServerProfile(
    id: json['id'] as String,
    name: json['name'] as String,
    username: json['username'] as String,
    lan: json['lan'] == null ? null : Uri.parse(json['lan'] as String),
    remote: json['remote'] == null ? null : Uri.parse(json['remote'] as String),
    insecureLan: json['insecure_lan'] == true,
  );

  final String id;
  final String name;
  final String username;
  final Uri? lan;
  final Uri? remote;
  final bool insecureLan;

  String get scope => '${id.length}:$id$username';

  Json toJson() => {
    'id': id,
    'name': name,
    'username': username,
    'lan': lan?.toString(),
    'remote': remote?.toString(),
    'insecure_lan': insecureLan,
  };
}

class QueueSnapshot {
  const QueueSnapshot(this.trackIds, this.index, this.positionMs, this.version);

  factory QueueSnapshot.fromJson(Json value) => QueueSnapshot(
    ((value['track_ids'] as List?) ?? []).cast<int>(),
    value['index'] as int? ?? 0,
    value['position_ms'] as int? ?? 0,
    value['version'] as int? ?? 0,
  );

  final List<int> trackIds;
  final int index;
  final int positionMs;
  final int version;

  Json toJson() => {
    'track_ids': trackIds,
    'index': index,
    'position_ms': positionMs,
    'version': version,
  };
}

class SyncedLyrics {
  SyncedLyrics(this.text) {
    final timeTag = RegExp(r'\[(\d+):(\d{2})(?:[.:](\d{1,3}))?\]');
    final offsetTag = RegExp(r'^\[offset:([+-]?\d+)\]$', multiLine: true);
    final offset =
        int.tryParse(offsetTag.firstMatch(text)?.group(1) ?? '') ?? 0;
    for (final line in text.split('\n')) {
      final matches = timeTag.allMatches(line).toList();
      if (matches.isEmpty) continue;
      final words = line.substring(matches.last.end).trim();
      if (words.isEmpty) continue;
      for (final match in matches) {
        final minute = int.parse(match.group(1)!);
        final second = int.parse(match.group(2)!);
        final fraction = (match.group(3) ?? '').padRight(3, '0');
        final ms =
            minute * 60000 + second * 1000 + int.parse(fraction) + offset;
        lines.add((Duration(milliseconds: ms), words));
      }
    }
    lines.sort((a, b) => a.$1.compareTo(b.$1));
  }

  final String text;
  final lines = <(Duration, String)>[];

  int activeLine(Duration position) {
    var low = 0;
    var high = lines.length;
    while (low < high) {
      final midpoint = (low + high) ~/ 2;
      if (lines[midpoint].$1 <= position) {
        low = midpoint + 1;
      } else {
        high = midpoint;
      }
    }
    return low - 1;
  }
}
