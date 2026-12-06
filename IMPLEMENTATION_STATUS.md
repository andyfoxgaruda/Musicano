# Implementation status

This feature branch contains a working local-library milestone. Evidence below distinguishes server and client tests from complete installation, real-client and device acceptance.

## Acceptance workflow

| # | Criterion | Status and evidence |
| --- | --- | --- |
| 1 | Start with Docker Compose | CI built Linux AMD64 and ARM64 images and passed the Compose startup and restart smoke test on AMD64. Container runtime on ARM64 remains unverified. |
| 2 | Mount an existing library | The Compose smoke test mounted and automatically indexed generated audio from a host directory. Library permissions were tested separately. |
| 3 | Create the first administrator | Tested setup key, single first-use account, sign-in, rotation, revocation, and library permissions. |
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
- **Administration and sync** — configurable CORS, broader audit and device state coverage, library provisioning through Admin, fuller recommendation controls and the complete OpenAPI schema for larger discovery payloads.
- **Distribution** — installers and images build in CI. Signed release, native dependency redistribution review and physical-device acceptance are pending.

The Go dependency scan reported no known reachable vulnerabilities with Go 1.26.11 and the updated networking dependencies. CI runs the same scanner. See [CI runs](https://github.com/andyfoxgaruda/Musicano/actions) and [open issues](https://github.com/andyfoxgaruda/Musicano/issues).
