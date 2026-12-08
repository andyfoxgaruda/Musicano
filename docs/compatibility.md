# Compatibility and audio formats

## OpenSubsonic

Enable `MUSICANO_LEGACY_PASSWORD_AUTH=true` and configure a Subsonic player with the Musicano origin, your username and password. The API is under `/rest/`. It offers XML and JSON and handles legacy `p` password fields, `enc:` encoding and HTTP Basic credentials. Use HTTPS remotely. MD5 token authentication, API-key authentication and JSONP are outside the current compatibility profile.

Supported routes include authentication probes, music folders, catalogue browsing, albums, artists, genre, search, stream, download, artwork, lyrics, playlists, favourites, ratings, scrobbling, the account's current playback, play queue, scans, and sonic similarity and path extensions. Album and artist IDs come from library tags. Original audio is served regardless of the client's transcoding request. Try a third-party player with password authentication before adopting Musicano as its server.

## WebDAV

Enable `MUSICANO_WEBDAV=true`. Connect to `https://your-server.example/dav/` using HTTP Basic credentials. The root lists each library assigned to the account. File reads and properties use the same scope as REST. Write permission and the global write flag are required for uploads, folder creation, moves and recoverable deletion. Uploads create new audio paths. Moves and deletes currently operate on indexed files within one library. Depth 0 and 1 property listings are supported.

## Formats

| Format | Catalogue | Embedded editing | Playback |
| --- | --- | --- | --- |
| FLAC | Native comments, sample properties and audio identity | Vorbis comments and front cover | Original bytes. Client output needs device verification. |
| WAV | Extension and FFprobe when readable | Pending | Original-byte range and download tested with synthetic PCM. |
| ALAC, MP3, AAC, M4A, AIFF, Ogg Vorbis, Opus, WavPack, APE, DSF, DFF | Extension detection and best-effort FFprobe | Pending | Original-byte transport available. Per-format decoder and hardware checks pending. |

FFprobe reads a confined stream. Containers that require seeking and malformed files may only expose filename metadata. The client audio panel distinguishes source properties and decoder data from physical output. Windows exclusive mode is a request to libmpv. OS routing, DAC sample rate and bit-perfect playback require device-specific validation. Android audio output follows device routing and Android media controls are exposed through the playback service.

## Providers

Local library sources provide scoped streaming and downloads. MusicBrainz returns recording metadata from an explicit query. ListenBrainz accepts one recording MBID and returns scored related recordings from a public dataset. Both are disabled until the administrator configures a contact value. Musicano sends these explicit requests through fixed HTTPS endpoints and keeps playback history local. [MusicBrainz Search](https://musicbrainz.org/doc/MusicBrainz_API/Search) · [ListenBrainz Similar Recordings](https://labs.api.listenbrainz.org/similar-recordings)
