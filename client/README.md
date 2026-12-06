# Musicano client

Use Flutter 3.38.9. Windows builds require Visual Studio 2022 with the Desktop
development with C++ workload and a stable Rust MSVC toolchain for Windows
media controls. Android builds require JDK 17 and the SDK and NDK
versions selected by the pinned Flutter toolchain. Run `flutter doctor -v` to
check a target's tools.

Run these commands from `client/`.

```text
flutter pub get --enforce-lockfile
flutter analyze
flutter test
flutter build windows --release
flutter build apk --release --split-per-abi
```

Find the Windows runner under `build/windows/x64/runner/Release/` and APKs under
`build/app/outputs/flutter-apk/`. The local Android Gradle configuration uses
debug signing for sideloadable development builds. Release signing needs the
owner's Android signing key.

Connect to a Musicano administrator-configured server. Remote connections
require HTTPS. Enable the local HTTP switch only for a trusted network.
Musicano verifies the server identity before switching between the configured
addresses. Passwords are submitted at sign-in and refresh credentials are
stored in the device credential store.

Downloads use original bytes, resume with a strong server validator when
available and verify integrity before offline playback. The app stores
downloaded media, the browsed catalogue and queued listening events on this
device. Queue save and load are explicit actions in the queue menu.

When enabled on the server, MusicBrainz and ListenBrainz appear in Providers.
MusicBrainz searches its recording catalogue, and ListenBrainz shows recordings
related to a public MusicBrainz recording ID. Provider results link to
MusicBrainz metadata through a copy-link action.

Playback uses libmpv. Windows can request WASAPI exclusive output. Android
uses a media playback foreground service and responds to audio focus and
headphone disconnects. The audio panel reports the source and decoder
parameters. Output format, exclusive access, seamless transitions and hardware
behavior still need device validation.
