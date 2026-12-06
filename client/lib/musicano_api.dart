import 'dart:async';
import 'dart:convert';

import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:http/http.dart' as http;

import 'models.dart';

class ApiException implements Exception {
  const ApiException(this.status, this.message);
  final int status;
  final String message;

  @override
  String toString() => message;
}

const _profileKey = 'musicano.active-profile.v1';
const _refreshKey = 'musicano.active-refresh.v1';

class MusicanoApi {
  MusicanoApi({http.Client? client, FlutterSecureStorage? storage})
    : _client = client ?? http.Client(),
      _storage = storage ?? const FlutterSecureStorage();

  final http.Client _client;
  final FlutterSecureStorage _storage;
  ServerProfile? profile;
  Uri? _endpoint;
  DateTime? _endpointChecked;
  String? _access;
  String? _refresh;
  Future<void>? _refreshing;

  Uri? get endpoint => _endpoint;

  static Uri? parseEndpoint(String text, {bool allowHttp = false}) {
    final normalized = text.trim();
    if (normalized.isEmpty) return null;
    final uri = Uri.tryParse(normalized);
    if (uri == null ||
        !uri.hasAuthority ||
        uri.host.isEmpty ||
        uri.hasQuery ||
        uri.hasFragment ||
        uri.userInfo.isNotEmpty ||
        (uri.scheme != 'https' && !(allowHttp && uri.scheme == 'http'))) {
      throw const FormatException('Enter an HTTPS server URL.');
    }
    return uri.replace(path: uri.path.replaceFirst(RegExp(r'/+$'), ''));
  }

  Future<ServerProfile?> restore() async {
    final saved = await _storage.read(key: _profileKey);
    if (saved == null) return null;
    final refresh = await _storage.read(key: _refreshKey);
    if (refresh == null) return null;
    profile = ServerProfile.fromJson(jsonDecode(saved) as Json);
    _refresh = refresh;
    return profile;
  }

  Future<void> login({
    required Uri? lan,
    required Uri? remote,
    required bool insecureLan,
    required String username,
    required String password,
  }) async {
    if (lan == null && remote == null) {
      throw const FormatException('Enter a local or remote server URL.');
    }
    if (remote != null) parseEndpoint(remote.toString());
    if (lan != null) parseEndpoint(lan.toString(), allowHttp: insecureLan);
    Json? identity;
    Uri? connected;
    for (final candidate in {lan, remote}.whereType<Uri>()) {
      identity = await _probe(candidate);
      if (identity != null) {
        connected = candidate;
        break;
      }
    }
    if (identity == null || connected == null) {
      throw const ApiException(0, 'Could not reach a Musicano server.');
    }
    if (identity['setup_required'] == true) {
      throw const ApiException(
        0,
        'Set up the server administrator in your browser first.',
      );
    }
    final id = identity['id'] as String;
    final alternate = connected == lan ? remote : lan;
    if (alternate != null && alternate != connected) {
      final other = await _probe(alternate);
      if (other != null && other['id'] != id) {
        throw const ApiException(
          0,
          'These URLs identify different Musicano servers.',
        );
      }
    }
    final credentials = await _jsonAt(
      connected,
      'POST',
      '/auth/login',
      body: {'username': username, 'password': password},
    );
    final next = ServerProfile(
      id: id,
      name: identity['name'] as String,
      username: username,
      lan: lan,
      remote: remote,
      insecureLan: insecureLan,
    );
    await _storeCredentials(credentials);
    await _storage.write(key: _profileKey, value: jsonEncode(next.toJson()));
    profile = next;
    _endpoint = connected;
    _endpointChecked = DateTime.now();
  }

  Future<void> signOut() async {
    try {
      await json('POST', '/auth/logout');
    } on Exception {
      // Clear this device's credentials even while the server is offline.
    } finally {
      profile = null;
      _access = null;
      _refresh = null;
      _endpoint = null;
      _endpointChecked = null;
      await _storage.delete(key: _profileKey);
      await _storage.delete(key: _refreshKey);
    }
  }

  Uri _uri(Uri base, String path, [Map<String, String>? query]) =>
      base.replace(path: '${base.path}/api/v1$path', queryParameters: query);

  Future<http.StreamedResponse> _send(
    Uri base,
    String method,
    String path, {
    Map<String, String>? query,
    Json? body,
    String? access,
    Map<String, String> requestHeaders = const {},
    Duration timeout = const Duration(seconds: 15),
  }) {
    final request = http.Request(method, _uri(base, path, query))
      ..followRedirects = false
      ..headers.addAll(requestHeaders);
    if (access != null) request.headers['Authorization'] = 'Bearer $access';
    if (body != null) {
      request.headers['Content-Type'] = 'application/json';
      request.body = jsonEncode(body);
    }
    return _client.send(request).timeout(timeout);
  }

  Future<Json> _decode(http.StreamedResponse response) async {
    final status = response.statusCode;
    final body = await response.stream.bytesToString().timeout(
      const Duration(seconds: 15),
    );
    dynamic parsed;
    if (body.isNotEmpty) {
      try {
        parsed = jsonDecode(body);
      } on FormatException {
        if (status >= 200 && status < 300) rethrow;
      }
    }
    if (status < 200 || status >= 300) {
      final error = parsed is Json ? parsed['error'] : null;
      final message = error is Json ? error['message'] : error;
      throw ApiException(
        status,
        message is String ? message : 'Server request failed ($status).',
      );
    }
    return parsed as Json? ?? {};
  }

  Future<Json> _jsonAt(
    Uri base,
    String method,
    String path, {
    Json? body,
    Duration timeout = const Duration(seconds: 15),
  }) async =>
      _decode(await _send(base, method, path, body: body, timeout: timeout));

  Future<Json?> _probe(Uri location) async {
    try {
      final identity = await _jsonAt(
        location,
        'GET',
        '/server',
        timeout: const Duration(seconds: 3),
      ).timeout(const Duration(seconds: 4));
      final id = identity['id'];
      if (id is String && id.isNotEmpty && identity['name'] is String) {
        return identity;
      }
    } on Exception {
      return null;
    }
    return null;
  }

  Future<Uri> _connect({Uri? skip, bool force = false}) async {
    final saved = profile;
    if (saved == null) {
      throw const ApiException(401, 'Connect to your server first.');
    }
    final previous = _endpoint;
    final checked = _endpointChecked;
    if (!force &&
        previous != null &&
        checked != null &&
        DateTime.now().difference(checked) < const Duration(seconds: 45)) {
      return previous;
    }
    for (final location in {saved.lan, saved.remote}.whereType<Uri>()) {
      if (location == skip) continue;
      parseEndpoint(
        location.toString(),
        allowHttp: location == saved.lan && saved.insecureLan,
      );
      if ((await _probe(location))?['id'] == saved.id) {
        _endpoint = location;
        _endpointChecked = DateTime.now();
        return location;
      }
    }
    _endpoint = null;
    _endpointChecked = null;
    throw const ApiException(0, 'Your Musicano server is unavailable.');
  }

  Future<void> _storeCredentials(Json credentials) async {
    final access = credentials['access_token'] as String;
    final refresh = credentials['refresh_token'] as String;
    await _storage.write(key: _refreshKey, value: refresh);
    _access = access;
    _refresh = refresh;
  }

  Future<void> _refreshAt(Uri at) {
    final current = _refreshing;
    if (current != null) return current;
    final refresh = _refresh;
    if (refresh == null) {
      throw const ApiException(401, 'Sign in again to reconnect.');
    }
    final operation = () async {
      final credentials = await _jsonAt(
        at,
        'POST',
        '/auth/refresh',
        body: {'refresh_token': refresh},
      );
      await _storeCredentials(credentials);
    }();
    _refreshing = operation.whenComplete(() => _refreshing = null);
    return _refreshing!;
  }

  Future<(Uri, String)> playbackAccess() async {
    final at = await _connect();
    if (_access == null) await _refreshAt(at);
    return (at, _access!);
  }

  Future<http.StreamedResponse> request(
    String method,
    String path, {
    Map<String, String>? query,
    Json? body,
    Map<String, String> headers = const {},
  }) async {
    Future<http.StreamedResponse> send(Uri at) async {
      if (_access == null) await _refreshAt(at);
      final used = _access!;
      var response = await _send(
        at,
        method,
        path,
        body: body,
        query: query,
        access: used,
        requestHeaders: headers,
      );
      if (response.statusCode == 401) {
        await response.stream.drain<void>();
        if (used == _access) await _refreshAt(at);
        response = await _send(
          at,
          method,
          path,
          body: body,
          query: query,
          access: _access,
          requestHeaders: headers,
        );
      }
      return response;
    }

    final uri = await _connect();
    try {
      return await send(uri);
    } on TimeoutException {
      if (method != 'GET' && method != 'HEAD') rethrow;
      return send(await _connect(skip: uri, force: true));
    } on http.ClientException {
      if (method != 'GET' && method != 'HEAD') rethrow;
      return send(await _connect(skip: uri, force: true));
    }
  }

  Future<Json> json(
    String method,
    String path, {
    Map<String, String>? query,
    Json? body,
  }) async => _decode(await request(method, path, query: query, body: body));

  Future<List<Track>> tracks(String path, {Map<String, String>? query}) async {
    final data = await json('GET', path, query: query);
    return ((data['tracks'] as List?) ?? [])
        .whereType<Json>()
        .map(Track.fromJson)
        .toList();
  }

  Uri streamUri(Uri at, int id) => _uri(at, '/tracks/$id/stream');

  Future<List<int>> artwork(int id) async {
    final response = await request('GET', '/artwork/$id');
    if (response.statusCode != 200) {
      await response.stream.drain<void>();
      return [];
    }
    final bytes = <int>[];
    await for (final chunk in response.stream.timeout(
      const Duration(seconds: 10),
    )) {
      bytes.addAll(chunk);
      if (bytes.length > 8 * 1024 * 1024) return [];
    }
    return bytes;
  }
}
