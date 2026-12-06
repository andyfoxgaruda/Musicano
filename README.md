# Musicano

Musicano is a self-hosted music library and discovery service. It streams original files, lets authorized listeners manage their collection, and uses local audio analysis and private listening activity to help find overlooked music.

## Run locally

Copy `.env.example` to `.env`, set the path to your music collection and choose a unique setup key of at least 16 characters. Then run:

```sh
docker compose up --build -d
```

Open [Musicano Admin](http://localhost:4747/admin/). Create the first administrator and watch the scan and audio analysis. Setup uses the files already in your directory. Give writable access explicitly when you want to edit originals.

- [Install the server, configure a reverse proxy, and restore backups](docs/installation.md)
- [Build and test the Windows and Android clients](docs/testing.md)
- [API specification](server/internal/musicano/openapi.yaml), also served at `/api/v1/openapi.yaml`
- [OpenSubsonic, WebDAV, and audio capability details](docs/compatibility.md)
- [Architecture](docs/architecture.md), [roadmap](ROADMAP.md), and [acceptance status](IMPLEMENTATION_STATUS.md)
- [License and third-party references](docs/references.md)

## Contributing

Branch from `develop` and open pull requests into `develop`. Promote reviewed milestones to `main` with passing tests. Follow the [contributor instructions](AGENTS.md).
