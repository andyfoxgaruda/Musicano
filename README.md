# Musicano

Musicano is a self-hosted music library and discovery service. It streams original files, lets authorized listeners manage their collection, and uses local audio analysis and private listening activity to help find overlooked music.

## Run locally

Create a `music` directory beside `compose.yaml` and put your audio files there. Start the server and read its first-run link.

```sh
docker compose up -d
docker compose logs musicano
```

Open the one-time link printed by Musicano to create the first administrator. After setup, sign in at [Musicano Admin](http://localhost:4747/admin/). Use **Libraries** to register and scan configured music folders, and **Connections** to see client addresses and enabled protocols.

For the published Docker image and native server downloads, use the [Musicano download page](https://andyfoxgaruda.github.io/Musicano/).

- [Install the server, configure a reverse proxy, and restore backups](docs/installation.md)
- [Build and test the Windows and Android clients](docs/testing.md)
- [Windows feature preview and Mornye build instructions](client-rebuild/README.md)
- [API specification](server/internal/musicano/openapi.yaml), also served at `/api/v1/openapi.yaml`
- [OpenSubsonic, WebDAV, and audio capability details](docs/compatibility.md)
- [Architecture](docs/architecture.md), [roadmap](ROADMAP.md), and [acceptance status](IMPLEMENTATION_STATUS.md)
- [License and third-party references](docs/references.md)

## Contributing

Branch from `develop` and open pull requests into `develop`. Promote reviewed milestones to `main` with passing tests. Follow the [contributor instructions](AGENTS.md).
