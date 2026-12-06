import 'dart:async';

import 'package:flutter/material.dart';

import 'cache.dart';
import 'downloads.dart';
import 'library.dart';
import 'musicano_api.dart';
import 'playback.dart';

class ClientServices {
  ClientServices(this.api, this.cache, this.playback, this.initialTheme)
    : downloads = Downloads(cache, api);

  final MusicanoApi api;
  final LocalCache cache;
  final MusicPlayback playback;
  final Downloads downloads;
  final ThemeMode initialTheme;
}

class MusicanoApp extends StatefulWidget {
  const MusicanoApp({required this.services, super.key});

  final ClientServices services;

  @override
  State<MusicanoApp> createState() => _MusicanoAppState();
}

class _MusicanoAppState extends State<MusicanoApp> {
  late var theme = widget.services.initialTheme;

  ThemeData _theme(Brightness brightness) {
    final dark = brightness == Brightness.dark;
    final colors = ColorScheme.fromSeed(
      seedColor: const Color(0xffc96242),
      brightness: brightness,
      surface: dark ? const Color(0xff171716) : const Color(0xfffcf8f3),
    );
    return ThemeData(
      colorScheme: colors,
      brightness: brightness,
      navigationRailTheme: NavigationRailThemeData(
        backgroundColor: dark
            ? const Color(0xff1e1d1b)
            : const Color(0xfff2ebe4),
      ),
      inputDecorationTheme: const InputDecorationTheme(
        border: OutlineInputBorder(),
      ),
      sliderTheme: const SliderThemeData(trackHeight: 3),
      visualDensity: VisualDensity.standard,
    );
  }

  @override
  Widget build(BuildContext context) => MaterialApp(
    title: 'Musicano',
    theme: _theme(Brightness.light),
    darkTheme: _theme(Brightness.dark),
    themeMode: theme,
    home: widget.services.api.profile == null
        ? SignInScreen(
            api: widget.services.api,
            connected: () => setState(() {}),
          )
        : LibraryScreen(
            services: widget.services,
            theme: theme,
            onTheme: (value) {
              setState(() => theme = value);
              unawaited(widget.services.cache.setSetting('theme', value.name));
            },
            onSignOut: () async {
              widget.services.downloads.pauseAll();
              await widget.services.playback.clear();
              await widget.services.api.signOut();
              widget.services.downloads.progress.clear();
              if (mounted) setState(() {});
            },
          ),
  );
}

class SignInScreen extends StatefulWidget {
  const SignInScreen({required this.api, required this.connected, super.key});
  final MusicanoApi api;
  final VoidCallback connected;

  @override
  State<SignInScreen> createState() => _SignInScreenState();
}

class _SignInScreenState extends State<SignInScreen> {
  final lan = TextEditingController();
  final remote = TextEditingController();
  final user = TextEditingController();
  final password = TextEditingController();
  var allowLanHttp = false;
  var busy = false;
  String? error;

  Future<void> _connect() async {
    if (busy) return;
    setState(() {
      busy = true;
      error = null;
    });
    try {
      if (user.text.trim().isEmpty || password.text.isEmpty) {
        throw const FormatException('Enter your username and password.');
      }
      await widget.api.login(
        lan: MusicanoApi.parseEndpoint(lan.text, allowHttp: allowLanHttp),
        remote: MusicanoApi.parseEndpoint(remote.text),
        insecureLan: allowLanHttp,
        username: user.text.trim(),
        password: password.text,
      );
      password.clear();
      widget.connected();
    } on Exception catch (failure) {
      if (mounted) {
        setState(
          () => error = failure is FormatException
              ? failure.message
              : failure.toString(),
        );
      }
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  @override
  void dispose() {
    lan.dispose();
    remote.dispose();
    user.dispose();
    password.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Scaffold(
    body: SafeArea(
      child: Center(
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(24),
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 440),
            child: AutofillGroup(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Align(
                    alignment: Alignment.centerLeft,
                    child: Icon(
                      Icons.graphic_eq_rounded,
                      size: 44,
                      color: Theme.of(context).colorScheme.primary,
                    ),
                  ),
                  const SizedBox(height: 12),
                  Text(
                    'Musicano',
                    style: Theme.of(context).textTheme.displaySmall,
                  ),
                  const Padding(
                    padding: EdgeInsets.only(top: 8, bottom: 28),
                    child: Text(
                      'Connect to your music library. Enter one server address or both.',
                    ),
                  ),
                  TextField(
                    controller: lan,
                    keyboardType: TextInputType.url,
                    textInputAction: TextInputAction.next,
                    decoration: const InputDecoration(
                      labelText: 'Local server URL',
                      hintText: 'https://music.home',
                    ),
                  ),
                  SwitchListTile(
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Allow HTTP on my trusted local network'),
                    value: allowLanHttp,
                    onChanged: (value) => setState(() => allowLanHttp = value),
                  ),
                  TextField(
                    controller: remote,
                    keyboardType: TextInputType.url,
                    textInputAction: TextInputAction.next,
                    decoration: const InputDecoration(
                      labelText: 'Remote HTTPS URL',
                      hintText: 'https://music.example.com',
                    ),
                  ),
                  const SizedBox(height: 12),
                  TextField(
                    controller: user,
                    autofillHints: const [AutofillHints.username],
                    textInputAction: TextInputAction.next,
                    decoration: const InputDecoration(labelText: 'Username'),
                  ),
                  const SizedBox(height: 12),
                  TextField(
                    controller: password,
                    obscureText: true,
                    autofillHints: const [AutofillHints.password],
                    onSubmitted: (_) => unawaited(_connect()),
                    decoration: const InputDecoration(labelText: 'Password'),
                  ),
                  if (error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 12),
                      child: Text(
                        error!,
                        style: TextStyle(
                          color: Theme.of(context).colorScheme.error,
                        ),
                      ),
                    ),
                  const SizedBox(height: 20),
                  FilledButton(
                    onPressed: busy ? null : _connect,
                    child: Text(busy ? 'Connecting…' : 'Connect'),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    ),
  );
}
