import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:musicano/app.dart';
import 'package:musicano/models.dart';
import 'package:musicano/musicano_api.dart';
import 'package:musicano/providers_screen.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUp(() => FlutterSecureStorage.setMockInitialValues({}));

  test(
    'remote credentials require HTTPS and URLs reject query and user info',
    () {
      expect(
        () => MusicanoApi.parseEndpoint('http://music.example'),
        throwsFormatException,
      );
      expect(
        () => MusicanoApi.parseEndpoint('https://user@music.example'),
        throwsFormatException,
      );
      expect(
        () => MusicanoApi.parseEndpoint('https://music.example/?token=x'),
        throwsFormatException,
      );
      expect(
        MusicanoApi.parseEndpoint(
          'http://192.168.1.10:4747/',
          allowHttp: true,
        ).toString(),
        'http://192.168.1.10:4747',
      );
      expect(
        MusicanoApi.parseEndpoint('https://music.example/archive/').toString(),
        'https://music.example/archive',
      );
    },
  );

  test(
    'the remote endpoint is rechecked before fallback uses credentials',
    () async {
      var lanFailed = false;
      var changedRemote = false;
      final sent = <String>[];
      final api = MusicanoApi(
        client: MockClient((request) async {
          final host = request.url.host;
          final route = request.url.path;
          sent.add('$host $route ${request.headers['Authorization'] ?? ''}');
          if (route == '/api/v1/server') {
            return _json({
              'id': host == 'remote.example' && changedRemote
                  ? 'other'
                  : 'same',
              'name': 'Musicano',
            });
          }
          if (route == '/api/v1/auth/login') {
            return _json({
              'access_token': 'access',
              'refresh_token': 'refresh',
            });
          }
          if (lanFailed && host == 'lan.example') {
            throw http.ClientException('Offline', request.url);
          }
          return _json({'tracks': <Object>[]});
        }),
      );
      await api.login(
        lan: Uri.https('lan.example'),
        remote: Uri.https('remote.example'),
        insecureLan: false,
        username: 'listener',
        password: 'long-password',
      );
      lanFailed = true;
      changedRemote = true;
      await expectLater(api.tracks('/tracks'), throwsA(isA<ApiException>()));
      expect(
        sent.where(
          (line) =>
              line.contains('remote.example') && line.endsWith('Bearer access'),
        ),
        isEmpty,
      );
      changedRemote = false;
      expect(await api.tracks('/tracks'), isEmpty);
      expect(sent.last, 'remote.example /api/v1/tracks Bearer access');
    },
  );

  test('rotates expired access credentials and sends one retry', () async {
    var refreshes = 0;
    var calls = 0;
    final api = MusicanoApi(
      client: MockClient((request) async {
        expect(request.followRedirects, false);
        switch (request.url.path) {
          case '/api/v1/server':
            return _json({'id': 'server', 'name': 'Musicano'});
          case '/api/v1/auth/login':
            return _json({'access_token': 'old', 'refresh_token': 'refresh'});
          case '/api/v1/auth/refresh':
            refreshes++;
            expect(jsonDecode(request.body), {'refresh_token': 'refresh'});
            return _json({'access_token': 'new', 'refresh_token': 'rotated'});
          default:
            calls++;
            if (request.headers['Authorization'] == 'Bearer old') {
              return _json({'error': 'Expired'}, 401);
            }
            expect(request.headers['Authorization'], 'Bearer new');
            return _json({
              'tracks': [
                {'id': 1, 'title': 'Test track'},
              ],
            });
        }
      }),
    );
    await api.login(
      lan: null,
      remote: Uri.https('remote.example'),
      insecureLan: false,
      username: 'listener',
      password: 'long-password',
    );
    expect((await api.tracks('/tracks')).single.id, 1);
    expect(calls, 2);
    expect(refreshes, 1);
  });

  test('lyrics support offsets, multiple tags, and subsecond timing', () {
    final lyrics = SyncedLyrics(
      '[offset:-100]\n[00:01.25][00:05]A refrain\n[00:03.005]A verse',
    );
    expect(lyrics.lines, [
      (const Duration(milliseconds: 1150), 'A refrain'),
      (const Duration(milliseconds: 2905), 'A verse'),
      (const Duration(milliseconds: 4900), 'A refrain'),
    ]);
    expect(lyrics.activeLine(const Duration(seconds: 2)), 0);
    expect(lyrics.activeLine(Duration.zero), -1);
    expect(lyrics.activeLine(const Duration(seconds: 6)), 2);
  });

  testWidgets('sign-in explains how to enter a server URL', (tester) async {
    final api = MusicanoApi();
    await tester.pumpWidget(
      MaterialApp(
        home: SignInScreen(api: api, connected: () {}),
      ),
    );
    expect(find.text('Musicano'), findsOneWidget);
    expect(find.text('Local server URL'), findsOneWidget);
    expect(find.text('Remote HTTPS URL'), findsOneWidget);
    final connect = find.widgetWithText(FilledButton, 'Connect');
    await tester.ensureVisible(connect);
    await tester.tap(connect);
    await tester.pumpAndSettle();
    expect(find.text('Enter your username and password.'), findsOneWidget);
  });

  testWidgets(
    'MusicBrainz search renders metadata and offers related recordings',
    (tester) async {
      const recording = '89ed6d46-0a36-4ce1-a7a4-878a19bd18c2';
      final api = MusicanoApi(
        client: MockClient((request) async {
          switch (request.url.path) {
            case '/api/v1/server':
              return _json({'id': 'server', 'name': 'Musicano'});
            case '/api/v1/auth/login':
              return _json({
                'access_token': 'access',
                'refresh_token': 'refresh',
              });
            case '/api/v1/providers/musicbrainz/search':
              expect(request.url.queryParameters, {'q': 'Night Signals'});
              return _json({
                'recordings': [
                  {
                    'mbid': recording,
                    'title': 'Night Signals',
                    'artists': [
                      {'name': 'Fixture'},
                    ],
                  },
                ],
              });
            case '/api/v1/providers/listenbrainz/similar':
              expect(request.url.queryParameters, {'mbid': recording});
              return _json({
                'recordings': [
                  {'title': 'A Similar Recording'},
                ],
              });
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
      await tester.pumpWidget(
        MaterialApp(
          home: ProviderCatalogueScreen(
            api: api,
            id: 'musicbrainz',
            name: 'MusicBrainz',
            hasListenBrainz: true,
          ),
        ),
      );
      await tester.enterText(find.byType(TextField), 'Night Signals');
      await tester.tap(find.byTooltip('Search MusicBrainz'));
      await tester.pumpAndSettle();
      expect(find.text('Fixture'), findsOneWidget);
      await tester.tap(find.byTooltip('Recording actions'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Find similar recordings'));
      await tester.pumpAndSettle();
      expect(find.text('A Similar Recording'), findsOneWidget);
    },
  );
}

http.Response _json(Json value, [int status = 200]) => http.Response(
  jsonEncode(value),
  status,
  headers: {'Content-Type': 'application/json'},
);
