# References and third-party notices

Musicano's code is licensed under [AGPL-3.0-only](../LICENSE). Project references informed the architecture and interaction design. Musicano uses its own implementation and visual assets.

| Reference | Design input |
| --- | --- |
| [Navidrome](https://github.com/navidrome/navidrome) (GPL-3.0) | A single self-hosted server and lightweight administration. |
| [Gonic](https://github.com/sentriz/gonic) (GPL-3.0) | Scanner organization and Subsonic interoperability. |
| [Feishin](https://github.com/jeffvli/feishin) (GPL-3.0) | Practical browse, queue and playback patterns. |
| [Mornye Desktop](https://github.com/mornyeapp/Mornye-Desktop) (MIT) | Artwork presentation and desktop playback layout. |
| [AudioMuse-AI](https://github.com/NeptuneHub/AudioMuse-AI) (AGPL-3.0) | Automatic audio analysis and sonic playlists. |
| [Music Assistant](https://github.com/music-assistant/server) (Apache-2.0) | Modular capabilities and playback source resolution. |
| [ListenBrainz Troi](https://github.com/metabrainz/troi-recommendation-playground) (GPL-2.0 in repository metadata) | Candidate generation and independent ranking signals. |
| [OpenSubsonic](https://opensubsonic.net/) | Compatibility protocol and extension definitions. |
| [Go TagLib](https://github.com/sentriz/go-taglib) (LGPL-2.1) | Portable embedded tag editing approaches. |
| [Essentia](https://essentia.upf.edu/licensing_information.html) | Audio descriptor research and model licensing considerations. |

Go modules are pinned in `server/go.mod` and `server/go.sum`. Direct dependencies are [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) (BSD-3-Clause wrapper with public-domain SQLite), [fsnotify](https://github.com/fsnotify/fsnotify) (BSD-3-Clause), [gorilla/websocket](https://github.com/gorilla/websocket) (BSD-2-Clause), and [golang.org/x/net](https://pkg.go.dev/golang.org/x/net) (BSD-3-Clause). Lockfile entries record their transitive dependencies.

The container installs the Debian FFmpeg package and its dependencies. FFmpeg license terms follow its build configuration and the Debian package notices are available in `/usr/share/doc`. The Windows and Android clients use Dart [media_kit](https://pub.dev/packages/media_kit) (MIT) and native libmpv and FFmpeg components. Native binary licenses depend on the packaged build. Check the bundled license listings, upstream source versions, and corresponding-source obligations before redistributing compiled client installers or APKs. Client package versions are recorded in `client/pubspec.lock`.

Current analysis features are calculated from PCM. Musicano ships no pretrained model weights or commercial recordings.
