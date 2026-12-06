import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:musicano/cache.dart';
import 'package:musicano/downloads.dart';
import 'package:musicano/models.dart';
import 'package:musicano/musicano_api.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test(
    'resumes with a validator, saves original bytes and detects local corruption',
    () async {
      FlutterSecureStorage.setMockInitialValues({});
      final temp = await Directory.systemTemp.createTemp(
        'musicano-download-test',
      );
      final cache = await LocalCache.open(temp);
      addTearDown(() async {
        await cache.db.close();
        await temp.delete(recursive: true);
      });
      final bytes = utf8.encode('synthetic audio fixture');
      final digest = '"${sha256.convert(bytes)}"';
      const track = Track(
        id: 12,
        title: 'Signal',
        artist: 'Fixture',
        album: 'Tests',
        format: 'wav',
      );
      final api = MusicanoApi(
        client: MockClient((request) async {
          switch (request.url.path) {
            case '/api/v1/server':
              return http.Response('{"id":"fixture","name":"Musicano"}', 200);
            case '/api/v1/auth/login':
              return http.Response(
                '{"access_token":"a","refresh_token":"r"}',
                200,
              );
            case '/api/v1/tracks/12/download':
              expect(request.headers['Range'], 'bytes=5-');
              expect(request.headers['If-Range'], digest);
              return http.Response.bytes(
                bytes.sublist(5),
                206,
                headers: {
                  'content-range':
                      'bytes 5-${bytes.length - 1}/${bytes.length}',
                  'etag': digest,
                },
              );
            default:
              fail('Unexpected request: ${request.url.path}');
          }
        }),
      );
      await api.login(
        lan: null,
        remote: Uri.https('music.example'),
        insecureLan: false,
        username: 'listener',
        password: 'long-password',
      );
      final scope = api.profile!.scope;
      final finalPath = cache.downloadFile(scope, track.id, track.format);
      await finalPath.parent.create(recursive: true);
      await File('${finalPath.path}.partial').writeAsBytes(bytes.sublist(0, 5));
      await cache.saveDownload(
        scope,
        track.id,
        finalPath,
        bytes.length,
        digest,
      );
      final downloads = Downloads(cache, api);
      await downloads.start(track);
      final saved = await cache.verifiedDownload(scope, track);
      expect(saved, isNotNull, reason: downloads.progress[track.id]?.error);
      expect(await saved!.readAsBytes(), bytes);
      expect(
        await cache.library(scope, downloaded: true, query: 'fragile'),
        isEmpty,
      );
      expect(
        (await cache.library(
          scope,
          downloaded: true,
          query: 'fixture',
        )).single.id,
        track.id,
      );
      await saved.writeAsBytes(List.filled(bytes.length, 0));
      expect(await cache.verifiedDownload(scope, track), isNull);
    },
  );
}
