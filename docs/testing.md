# Reproducing the builds

Use Go 1.26.11, Flutter 3.38.9, and the platform tooling described in the [client README](../client/README.md). The [GitHub Actions workflow](../.github/workflows/build.yml) runs the same commands in clean checkouts.

## Go

Run from `server/`.

```sh
go mod verify
gofmt -l cmd internal
go vet ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
go test -v ./...
```

Put FFmpeg on PATH to run the real decoding and FLAC tag-write tests. Set `MUSICANO_TEST_FFPROBE=ffprobe` to exercise source metadata from FFprobe. Use `go test -race ./...` on supported Go hosts with a C toolchain. To build on Windows, use `go build ./cmd/musicano`. Linux cross-builds can use the following command, setting `GOARCH` to `amd64` or `arm64`.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o musicano-linux-amd64 ./cmd/musicano
```

## Container

Run `docker compose config --quiet` and `docker compose up --build --wait` from the repository root. Use the setup instructions in [Installation](installation.md). To build both supported target architectures locally with Buildx and QEMU or compatible native builders, run:

```sh
docker buildx build --platform linux/amd64,linux/arm64 --output type=oci,dest=musicano-image.tar .
```

The CI Compose smoke test uses `scripts/compose-smoke.py` against a dedicated instance and temporary setup credentials. It generates a WAV fixture, verifies indexing and analysis, tests the byte ranges and full download, and checks that server identity and a favourite survive restart.

## Client

Run from `client/`.

```text
flutter pub get --enforce-lockfile
dart format --output=none --set-exit-if-changed lib test
flutter analyze
flutter test
flutter build windows --release
flutter build apk --debug
```

To package the release runner on Windows, build it first and run `ISCC.exe deployments/windows/musicano.iss` from the repository root with Inno Setup 6. The resulting development artifacts are unsigned on Windows and debug-signed on Android. Publication and release signing require owner approval.

## Device acceptance

Test the same library using the Windows installer and Android APK. Include a DAC and Bluetooth output, tracks with distinct sample rates, and a two-track gapless album. Verify actual output capabilities on the device or OS. Separately confirm installation, background controls, seek and download integrity, remote failover, restoration after process restart, and compatibility with a third-party OpenSubsonic client and conventional WebDAV client.
