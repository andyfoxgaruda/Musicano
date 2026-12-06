import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:path/path.dart' as p;
import 'package:sqflite_common_ffi/sqflite_ffi.dart';

import 'models.dart';
import 'musicano_api.dart';

class LocalCache {
  LocalCache(this.directory, this.db);

  final Directory directory;
  final Database db;

  static Future<LocalCache> open(Directory directory) async {
    await directory.create(recursive: true);
    sqfliteFfiInit();
    final db = await databaseFactoryFfi.openDatabase(
      p.join(directory.path, 'library.sqlite3'),
      options: OpenDatabaseOptions(
        version: 1,
        onCreate: (db, version) async {
          await db.execute('''
            CREATE TABLE tracks (
              scope TEXT NOT NULL, id INTEGER NOT NULL, metadata TEXT NOT NULL,
              title TEXT NOT NULL, artist TEXT NOT NULL, album TEXT NOT NULL,
              favourite INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (scope, id)
            )
          ''');
          await db.execute('''
            CREATE TABLE downloads (
              scope TEXT NOT NULL, id INTEGER NOT NULL, path TEXT NOT NULL,
              checksum TEXT NOT NULL, total INTEGER NOT NULL, validator TEXT,
              ready INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(scope, id)
            )
          ''');
          await db.execute('''
            CREATE TABLE pending_events (
              id INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, body TEXT NOT NULL
            )
          ''');
          await db.execute(
            'CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)',
          );
        },
      ),
    );
    return LocalCache(directory, db);
  }

  Future<String?> setting(String key) async {
    final rows = await db.query('settings', where: 'key=?', whereArgs: [key]);
    return rows.firstOrNull?['value'] as String?;
  }

  Future<void> setSetting(String key, String value) async {
    await db.insert('settings', {
      'key': key,
      'value': value,
    }, conflictAlgorithm: ConflictAlgorithm.replace);
  }

  Future<void> remember(String scope, Iterable<Track> tracks) async {
    final batch = db.batch();
    for (final track in tracks) {
      batch.rawInsert(
        '''
        INSERT INTO tracks (scope, id, metadata, title, artist, album)
        VALUES (?, ?, ?, ?, ?, ?)
        ON CONFLICT(scope, id) DO UPDATE SET metadata=excluded.metadata,
          title=excluded.title, artist=excluded.artist, album=excluded.album
      ''',
        [
          scope,
          track.id,
          jsonEncode(track.toJson()),
          track.title,
          track.artist,
          track.album,
        ],
      );
    }
    await batch.commit(noResult: true);
  }

  Future<Track?> track(String scope, int id) async {
    final rows = await db.query(
      'tracks',
      where: 'scope=? AND id=?',
      whereArgs: [scope, id],
    );
    return rows.isEmpty ? null : _track(rows.single);
  }

  Future<List<Track>> library(
    String scope, {
    String query = '',
    bool downloaded = false,
    bool favourite = false,
    int limit = 100,
    int offset = 0,
  }) async {
    final match = query
        .replaceAll('\\', r'\\')
        .replaceAll('%', r'\%')
        .replaceAll('_', r'\_');
    final rows = await db.rawQuery(
      '''
      SELECT tracks.metadata FROM tracks
      ${downloaded ? 'JOIN downloads USING (scope,id)' : ''}
      WHERE tracks.scope=?
      ${downloaded ? 'AND downloads.ready=1' : ''}
      ${favourite ? 'AND tracks.favourite=1' : ''}
      AND (title LIKE ? ESCAPE '\\' OR artist LIKE ? ESCAPE '\\' OR album LIKE ? ESCAPE '\\')
      ORDER BY title COLLATE NOCASE, id LIMIT ? OFFSET ?
    ''',
      [scope, '%$match%', '%$match%', '%$match%', limit, offset],
    );
    return rows.map(_track).toList();
  }

  Track _track(Map<String, Object?> row) =>
      Track.fromJson(jsonDecode(row['metadata'] as String) as Json);

  Future<void> replaceFavourites(String scope, List<Track> tracks) async {
    await remember(scope, tracks);
    await db.transaction((tx) async {
      await tx.update(
        'tracks',
        {'favourite': 0},
        where: 'scope=?',
        whereArgs: [scope],
      );
      final batch = tx.batch();
      for (final track in tracks) {
        batch.update(
          'tracks',
          {'favourite': 1},
          where: 'scope=? AND id=?',
          whereArgs: [scope, track.id],
        );
      }
      await batch.commit(noResult: true);
    });
  }

  Future<void> record(String scope, Json event) async {
    await db.insert('pending_events', {
      'scope': scope,
      'body': jsonEncode(event),
    });
  }

  Future<void> syncEvents(String scope, MusicanoApi api) async {
    final pending = await db.query(
      'pending_events',
      where: 'scope=?',
      whereArgs: [scope],
      orderBy: 'id',
      limit: 100,
    );
    for (final row in pending) {
      if (api.profile?.scope != scope) return;
      final body = jsonDecode(row['body'] as String) as Json;
      try {
        await api.json('POST', '/playback/events', body: body);
      } on ApiException catch (error) {
        if (error.status == 400 && body.remove('occurred_at') != null) {
          await api.json('POST', '/playback/events', body: body);
        } else if (error.status != 404 &&
            error.status != 403 &&
            error.status != 422) {
          rethrow;
        }
      }
      await db.delete(
        'pending_events',
        where: 'scope=? AND id=?',
        whereArgs: [scope, row['id']],
      );
    }
  }

  Future<Map<String, Object?>?> downloadRecord(String scope, int id) async {
    final rows = await db.query(
      'downloads',
      where: 'scope=? AND id=?',
      whereArgs: [scope, id],
    );
    return rows.isEmpty ? null : rows.single;
  }

  Future<int> reservedDownloadBytes(String scope, int excludeId) async {
    final rows = await db.rawQuery(
      'SELECT COALESCE(SUM(total), 0) AS bytes FROM downloads WHERE scope=? AND id<>?',
      [scope, excludeId],
    );
    return rows.single['bytes'] as int;
  }

  Future<void> removeDownload(String scope, int id) async {
    final record = await downloadRecord(scope, id);
    if (record == null) return;
    final file = _storedFile(scope, record['path'] as String);
    for (final entry in [file, File('${file.path}.partial')]) {
      if (await entry.exists()) await entry.delete();
    }
    await db.delete(
      'downloads',
      where: 'scope=? AND id=?',
      whereArgs: [scope, id],
    );
  }

  File _storedFile(String scope, String name) {
    final folder = sha256.convert(utf8.encode(scope)).toString();
    return File(p.join(directory.path, 'downloads', folder, name));
  }

  Future<void> saveDownload(
    String scope,
    int id,
    File file,
    int total,
    String? validator, {
    String checksum = '',
    bool ready = false,
  }) async {
    await db.insert('downloads', {
      'scope': scope,
      'id': id,
      'path': p.basename(file.path),
      'total': total,
      'validator': validator,
      'checksum': checksum,
      'ready': ready ? 1 : 0,
    }, conflictAlgorithm: ConflictAlgorithm.replace);
  }

  File downloadFile(String scope, int id, String format) {
    final extension = format.toLowerCase().replaceAll(RegExp(r'[^a-z0-9]'), '');
    return _storedFile(scope, '$id.${extension.isEmpty ? 'audio' : extension}');
  }

  Future<File?> verifiedDownload(String scope, Track track) async {
    final record = await downloadRecord(scope, track.id);
    if (record == null || record['ready'] != 1) return null;
    final file = _storedFile(scope, record['path'] as String);
    if (!await file.exists() ||
        await file.length() != record['total'] ||
        (await sha256.bind(file.openRead()).first).toString() !=
            record['checksum']) {
      await db.delete(
        'downloads',
        where: 'scope=? AND id=?',
        whereArgs: [scope, track.id],
      );
      if (await file.exists()) await file.delete();
      return null;
    }
    return file;
  }
}
