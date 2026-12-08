# Implementation status

This feature branch contains a working local-library milestone. Evidence below distinguishes server and client tests from complete installation, real-client and device acceptance.

## Mornye client preview

- Mornye 5.5.1 source and notices are pinned in the [rebuild guide](client-rebuild/README.md). The existing Go server continues to provide the same REST API.
- The focused adapter check passed against the real server with generated audio. It verified sign-in, catalogue access, ranked mixes, and that bytes returned for a playback range matched the original download. A separate adapter check verified token refresh and rejection of a changed server identity.
- The original Windows appearance was captured before the changes. The Windows x64 release build completed, and its native Musicano window opened with Flutter and the Mornye desktop backend loaded. The screenshot helper failed to initialize for the rebuilt window. Visual comparison, playback through the graphical client, Android packaging and physical audio output still need validation.

## Mornye feature expansion

| Area | Implemented in the preview | Remaining |
| --- | --- | --- |
| Navigation and catalogue | Grouped sidebar links with persistent section folding, touch navigation from Home, album and artist artwork grids, server-backed search and sorting, and scoped folder browsing. | User-defined order and visibility, large-library benchmarks, and Feishin-style advanced filters, multi-selection and drag-and-drop in server views. |
| Discovery | Server-ranked Listen Now, personal and track radio, similarity, sonic journeys, mood mixes, unexplored music, history, resume, feedback and discovery presets. | Group-seeded album and artist radio, dedicated ranked shuffle, recommended-album shelves, radio-session continuation and longer-session evaluation. |
| Files and personal state | Original file upload and offline copy, FLAC tags and artwork, rename, move, recoverable delete and restore, server favourites, and versioned playlist creation, rename and append. | Bulk file operations, shared playlist reordering and item removal, playlist writes while disconnected and replay of unsent history. Existing WebDAV remains available to authorized clients. |
| Playback and audio | Uses Mornye's queue, player, lyrics, gapless setting, signal-path panel, settings and native output selection. Server tracks retain original file bytes. | Device verification for gapless transitions, decoded playback, USB DAC and exclusive output with Musicano tracks. |
| Connections and providers | Multiple saved profiles, verified HTTPS fallback, local catalogue and opted-in MusicBrainz/ListenBrainz metadata views. | Account-based streaming providers, lossless and unlimited blends, unified provider state and full native admin UI. |
| Platforms | Windows x64 preview. Touch navigation source shares upstream Mornye mobile components. | Screenshots and graphical checks of the expanded Windows views. Android SDK 37, NDK 30.0.16248370, an APK build and device tests. |

The Windows feature preview built and opened its native Musicano window. Go integration tests passed, including real FFmpeg metadata rewriting, library-scoped folder queries and versioned playlist append. The Dart adapter passed against generated audio on a disposable Go server. The original file and streamed upload had matching SHA-256 digests, and the requested stream range matched the original download.

The screenshot runtime failed during initialization, so the expanded views still need visual comparison. Flutter downloaded the Android engine artifacts and stopped because the host has no Android SDK. Upstream's Android build also requires the pinned NDK, a JDK and native toolchain setup.

## Server administration

Administrators can register an existing folder under a configured library parent, rename a library, browse its tracks, and queue an incremental scan or full verification of that library. The registry persists library IDs across restarts. Admin → Connections shows the current client URLs and enabled protocols, and can show a configured HTTPS proxy URL. Listener and protocol settings are deployment configuration. The Windows demo and disposable server checks verified indexing a generated track and accessing the new library through REST, WebDAV and OpenSubsonic. Library retirement and broader OpenSubsonic authentication remain pending.

## Acceptance workflow

| # | Criterion | Status and evidence |
| --- | --- | --- |
| 1 | Start with Docker Compose | CI built Linux AMD64 and ARM64 images and passed the Compose startup and restart smoke test on AMD64. Container runtime on ARM64 remains unverified. |
| 2 | Mount an existing library | The Compose smoke test mounted and automatically indexed generated audio from a host directory. Library permissions were tested separately. |
| 3 | Create the first administrator | Tested generated one-time setup links, explicit setup keys, single first-use account, sign-in, rotation, revocation, and library permissions. |
| 4 | Automatically scan and index | The Windows-hosted server indexed synthetic FLAC at startup. Polling and watcher hooks are implemented. Long-running watcher behavior and large libraries remain unverified. |
| 5 | Analyze the library | Tested actual FFmpeg PCM decoding and reuse by audio identity. Uses local spectral and temporal descriptors. Pretrained model integration remains unimplemented. |
| 6 | Install and open Windows or Android client | CI built the Windows x64 installer and Android debug APK. The portable Windows runner started and loaded Flutter, libmpv and system media controls. Installer execution and Android device installation remain unverified. |
| 7 | Connect over LAN | Client identity verification, local preference and failover tested against simulated endpoints. Physical-device LAN acceptance pending. |
| 8 | Browse the complete library | Paginated server routes, album/artist/genre grouping, and client catalogue implemented. Large-catalogue benchmarks and cross-format checks pending. |
| 9 | Play original audio | Byte-for-byte downloads, HTTP Range, seeking headers, and original FLAC decoded audio tested. Device playback needs validation. |
| 10 | Search tracks, artists and albums | Server search across these fields and client result browsing implemented. Search currently uses SQLite's built-in case folding. |
| 11 | Edit original embedded metadata | Real FLAC tag edit, decoding equivalence and preservation of analysis identity tested. Front cover edit implemented. Edits in other formats and bulk edits pending. |
| 12 | Upload, rename, move, and trash | Tested REST operations, no-overwrite behavior, path traversal, symlink confinement, restoration, and interruption recovery for trash. Bulk and cross-library moves pending. |
| 13 | Access files through WebDAV | HTTP Basic, PROPFIND, ranged GET, PUT, MOVE and recoverable DELETE tested. Conventional WebDAV client interoperability pending. |
| 14 | Connect a Subsonic-compatible player | XML/JSON compatibility tests passed, including original-byte ranges, library browsing, playlists, favourites, queues and sonic endpoints. Third-party app connection and token-based auth are unverified or pending. |
| 15 | Play a personal station | Local station and seeded track radio implemented with persisted session feedback and server ranking tests. Long-session player acceptance pending. |
| 16 | Discover unplayed music | Ranking tests exercise novelty, repetition avoidance, independent taste examples and sonic bridges. Evaluation with real listening data pending. |
| 17 | Learn from skips, favourites and history | Feedback, history and favourites tested. Skip and explicit dislikes are distinct inputs. Cross-device behavior on hardware pending. |
| 18 | Synchronize playlists and history | Server playlist version conflicts, queue versions, shared state and idempotent events tested. Offline playlist edits and full device-state synchronization remain partial. |
| 19 | Connect remotely through HTTPS | A local Caddy reverse-proxy test verified certificate validation, authenticated Range streaming and WebSocket upgrades. Public DNS, other proxy examples, and off-LAN connectivity remain unverified. |
| 20 | Download and listen offline | Flutter tests cover original-byte resumed downloads, integrity and SQLite storage. Native playback of offline tracks pending. |
| 21 | Configure an online provider | Optional MusicBrainz and ListenBrainz metadata adapters are discoverable by capability. Adapter tests and direct public endpoint checks passed. Account-based streaming provider integrations remain pending. |
| 22 | Browse or play supported online music | Metadata-only search and related-recording lookup are available. Android/Windows playback from subscription services remains unimplemented. |
| 23 | Blend local and online recommendations | Unimplemented. Requires supported playable online sources, source selection and independent recording identity. |
| 24 | Inspect the actual audio signal path | UI reports source attributes and decoder data. Physical output rate, end-to-end DSP, actual exclusive mode, DAC and gapless behavior require hardware validation. |
| 25 | Restart without losing data | Native Windows and Compose restarts preserved server identity, session, track, favourite and original bytes. Snapshot creation and trash interruption recovery are tested. Full snapshot restore acceptance remains pending. |

## Other scope gaps

- **Library and media** — album-level trash, bulk rename and tag editing, a complete recording/edition/source data model, persistent artwork caching, and Unicode-aware indexing at scale.
- **Client** — additional polish and design validation, full metadata-editing UI, Android Auto, hardware switching and measured audio output, LAN discovery, and automatic live handoff after network changes.
- **Discovery** — pretrained embeddings, collaborative ranking, explicit mood presets, longer sonic journeys and opt-in evaluations for larger libraries.
- **Administration and sync** — configurable CORS, broader audit and device state coverage, library retirement through Admin, fuller recommendation controls and the complete OpenAPI schema for larger discovery payloads.
- **Distribution** — installers and images build in CI. Signed release, native dependency redistribution review and physical-device acceptance are pending.

The Go dependency scan reported no known reachable vulnerabilities with Go 1.26.11 and the updated networking dependencies. CI runs the same scanner. See [CI runs](https://github.com/andyfoxgaruda/Musicano/actions) and [open issues](https://github.com/andyfoxgaruda/Musicano/issues).
