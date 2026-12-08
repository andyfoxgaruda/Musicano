# Installation

## Docker Compose

1. Copy `.env.example` to `.env`.
2. Set `MUSICANO_HOST_MUSIC` to the path of your collection. Give container UID/GID 10001 read access to its files and traverse access to directories.
3. Run `docker compose up -d`.
4. Run `docker compose logs musicano` and open the first-run link to create the administrator.
5. Check scan and analysis progress on the dashboard.

The provided Compose file builds from source and stores SQLite state in the `musicano-data` volume. It binds port 4747 to loopback. Set `MUSICANO_BIND_ADDRESS` to a trusted LAN address when other devices need direct access. Keep the music bind read-only for playback. To enable writes, set `MUSICANO_MUSIC_READ_ONLY=false` and `MUSICANO_WRITE_FILES=true`, then grant the container user write access to the target directories and assign write permission in Admin. Use an existing same-filesystem path for moves, uploads and trash.

## Native Go server

Install Go 1.26.11 and FFmpeg with FFprobe available on PATH. Create separate music and data directories. From `server/`, run `go build -trimpath ./cmd/musicano` and start the resulting program with the settings below. On Windows the executable is `musicano.exe`.

| Setting | Default and purpose |
| --- | --- |
| `MUSICANO_LISTEN_HOST` | `127.0.0.1`. Set to a LAN IP for direct client access. |
| `MUSICANO_PORT` | `4747` |
| `MUSICANO_NAME` | `Musicano` |
| `MUSICANO_MUSIC_PATH` | `./music`. Multiple entries use your OS path-list delimiter, `;` on Windows and `:` on Linux. |
| `MUSICANO_LIBRARY_PARENT` | Optional directory whose existing child folders administrators may add as separate libraries. |
| `MUSICANO_PUBLIC_URL` | Optional HTTPS URL shown in Admin → Connections. Include a reverse-proxy path prefix if used. |
| `MUSICANO_DATA_PATH` | `./data`. Use a local disk with space for SQLite and backups. |
| `MUSICANO_SETUP_KEY` | Optional explicit key of at least 16 characters. With no key set, Musicano prints a one-time local setup link for the operator. |
| `MUSICANO_SCAN_ON_START` | `true` |
| `MUSICANO_SCAN_INTERVAL` | `6h` |
| `MUSICANO_WATCH_FILES` | `true`. Watch errors fall back to scans. |
| `MUSICANO_FFMPEG` | `ffmpeg`. Set `off` to disable analysis and artwork extraction. |
| `MUSICANO_FFPROBE` | `ffprobe`. Set `off` to use native FLAC metadata and filename data for other formats. |
| `MUSICANO_WRITE_FILES` | `false` |
| `MUSICANO_WEBDAV` | `false` |
| `MUSICANO_LEGACY_PASSWORD_AUTH` | `false`. Opt in to password-based Subsonic access. |
| `MUSICANO_MUSICBRAINZ_CONTACT` | Blank by default. An email address or HTTPS project contact enables explicit MusicBrainz recording searches. |
| `MUSICANO_LISTENBRAINZ_CONTACT` | Blank by default. An email address or HTTPS project contact enables explicit ListenBrainz similar-recording requests. |

## Manage libraries from Admin

Keep the main configured library in `MUSICANO_MUSIC_PATH`. To allow adding libraries in the browser, set the server's `MUSICANO_LIBRARY_PARENT` to a directory containing separate music folders. Keep server data outside that directory. For Docker, mount the parent inside the container and set `MUSICANO_LIBRARY_PARENT` to its container path in a Compose override. Example:

```yaml
services:
  musicano:
    environment:
      MUSICANO_LIBRARY_PARENT: /collections
    volumes:
      - ./collections:/collections:ro
```

Open Admin → Libraries → Add library. Enter a name and an existing relative folder such as `Albums`. Musicano adds the folder immediately, saves its identity across restarts, and queues an initial scan. Set user access in Admin → Users. Rename changes the display name and WebDAV folder label while preserving the library ID. Scan changes reuses existing metadata when the file is unchanged. Verify files re-reads that library's files and reconciles missing entries without deleting originals.

Admin → Connections shows the addresses for Musicano, password-based OpenSubsonic and WebDAV according to the server's settings. Set `MUSICANO_PUBLIC_URL` when a reverse proxy already provides HTTPS. Links in that panel report configuration and do not test external reachability. Direct LAN connections require a reachable listener or Docker host binding.

## Windows and Android clients

Use the `musicano-windows-x64` installer or the `musicano-android-debug` APK artifact from a passing [application build](../.github/workflows/build.yml). On Android, open the APK and permit installation from its source when prompted. Development APKs use a debug signing key. Windows and Android build instructions, toolchain requirements and output locations are in the [client README](../client/README.md).

Enter the server URL and your credentials. On a trusted LAN, enable local HTTP explicitly when using an HTTP endpoint. Remote authentication uses HTTPS with normal certificate validation. Enter both addresses to enable LAN preference and failover. Both addresses must publish the same Musicano server ID.

## Reverse proxy

Host Musicano at the domain root. Example configurations are available for [Nginx](../deployments/nginx/musicano.conf), [Caddy](../deployments/caddy/Caddyfile) and [Traefik](../deployments/traefik/musicano.yaml). For Nginx Proxy Manager, create a Proxy Host for the Musicano container or host address on port 4747, enable TLS and WebSocket support, and confirm access logs omit sensitive query strings. Keep the proxy upload limit at least as large as the largest intended upload. Preserve the Range, If-Range and Upgrade request headers and avoid caching authenticated audio.

Where clients send remote passwords for WebDAV or Subsonic, use HTTPS end to end to the reverse proxy and restrict who can reach the origin. The application throttles login attempts by the peer address, so proxied clients share the proxy's rate limit.

## Backup and restore

Click **Create backup** in Admin or call `POST /api/v1/admin/backup`. The service writes a consistent SQLite snapshot under `backups/` in its data directory. Copy that snapshot and back up the separate music tree, including `.musicano/` if using trash. Keep database snapshots private.

To restore, stop Musicano, retain a copy of the existing data directory, and restore the chosen snapshot as `musicano.db` in a clean data directory. Give the runtime account access before starting the server. Use the original library paths to preserve existing library IDs and permissions.

## Troubleshooting

- Confirm that the music directory exists, that the runtime user can traverse it, and that the library is assigned to the listener.
- Check **Scan** and **Analysis** in Admin separately. A successful scan indexes original files even if media helper tools are unavailable.
- A failed analysis can be retried in Admin. Inspect the same track's metadata or use original download to verify source readability.
- For direct Docker LAN access, verify the published interface and host firewall. For remote connections, verify the proxy certificate and WebSocket upgrades.
- If a move or upload reports a conflict, inspect the destination before choosing another path. Restore a trashed item through Admin or the REST API.

If you restart the server before creating your administrator account, use the newest setup link. The fragment contains the setup token and is removed from the browser address before sign-in. Keep the setup link and bootstrap logs private until the first admin has been created.
