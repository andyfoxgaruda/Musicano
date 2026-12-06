import 'package:flutter/material.dart';
import 'package:media_kit/media_kit.dart';
import 'package:path_provider/path_provider.dart';

import 'app.dart';
import 'cache.dart';
import 'musicano_api.dart';
import 'playback.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  runApp(const Bootstrap());
}

class Bootstrap extends StatefulWidget {
  const Bootstrap({super.key});

  @override
  State<Bootstrap> createState() => _BootstrapState();
}

class _BootstrapState extends State<Bootstrap> {
  late var startup = _start();

  Future<ClientServices> _start() async {
    MediaKit.ensureInitialized();
    final cache = await LocalCache.open(await getApplicationSupportDirectory());
    final api = MusicanoApi();
    await api.restore();
    final playback = MusicPlayback(api, cache);
    await playback.initialize();
    final theme = switch (await cache.setting('theme')) {
      'light' => ThemeMode.light,
      'dark' => ThemeMode.dark,
      _ => ThemeMode.system,
    };
    return ClientServices(api, cache, playback, theme);
  }

  @override
  Widget build(BuildContext context) => FutureBuilder(
    future: startup,
    builder: (context, snapshot) {
      if (snapshot.data case final services?) {
        return MusicanoApp(services: services);
      }
      return MaterialApp(
        home: Scaffold(
          body: Center(
            child: snapshot.hasError
                ? Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const Text(
                        'Musicano could not initialize local storage or playback.',
                      ),
                      TextButton(
                        onPressed: () => setState(() => startup = _start()),
                        child: const Text('Try again'),
                      ),
                    ],
                  )
                : const CircularProgressIndicator(),
          ),
        ),
      );
    },
  );
}
