# Architecture

The Go process serves REST, WebSocket status events, the embedded admin UI, optional WebDAV and OpenSubsonic. Flutter clients consume the REST API and hand original media to libmpv. Library media remains in the configured directories. SQLite holds the catalogue, session hashes, user state and analysis results in WAL mode.

## Catalogue and files

Each configured root is opened through Go's rooted filesystem API. The scanner skips symbolic links and private working directories. It compares file size and modification time first, hashes new or changed files, and marks missing files after a complete root scan. A move within a library can preserve a track ID when the old path is missing and a single matching byte digest is found. Byte-identical files at distinct paths keep individual IDs. The dashboard counts duplicate bytes. Recording and release-edition linking across independent sources remains future work.

REST uploads stage and sync a file before creating its destination without replacement. Rename, move and trash operate within one library and require write permission. FLAC edits rewrite metadata blocks through atomic replacement and copy the audio frames unchanged. Audio identity for FLAC includes the stream information and audio frames. Other formats currently use whole-file identity.

SQLite coordinates catalogue and user updates. Trash and restore record their intent before moving bytes. The server reconciles an interrupted operation on startup and before scans. The scanner serializes local file writes while it scans a library. Use a dedicated writable library on a filesystem supporting hardlinks and atomic rename.

## Playback and discovery

Streaming uses the original file and Go's HTTP Range handling. The catalogue reports source properties from native FLAC parsing or FFprobe. Audio analysis decodes a bounded PCM sample independently using FFmpeg. A worker extracts spectral and temporal descriptors and stores versioned vectors by audio identity. It supports CPU-only operation, pause, resume and retry. Track playback uses a separate path that transfers the saved bytes.

The ranking service compares candidates against multiple positive examples and the current session. It adjusts for novelty, recent repetition, feedback and availability, then reranks for variety across artists and albums. Local station, track radio, discovery and favourite variants expose the actual signals that contributed. The optional external metadata endpoints require explicit configuration and explicit queries. Independent listening examples stay on the server. See the [implementation status](../IMPLEMENTATION_STATUS.md) for the scope of each feature.

## Security and synchronization

The first-use setup key authorizes administrator creation. Passwords use salted PBKDF2-HMAC-SHA-256. Access credentials expire after 15 minutes and refresh credentials rotate with a 30-day maximum session lifetime. SQLite stores token hashes. Flutter stores refresh credentials with system credential storage. Library read and write grants can be configured independently. The Go client-facing API uses bearer authentication and avoids browser cookies.

Playlists and queues use versioned writes. Stale clients receive HTTP 409 and can fetch the current version. Listening events can include a device event ID for idempotent replay. Availability and library permissions are rechecked on catalogue access. Authentication and recommendation data are private to each account.

For reverse proxy setup, live file authorization and local access details, see [Installation](installation.md).
