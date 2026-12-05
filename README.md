# archloong

Server-side REST API for [loongarchlinux.org](https://loongarchlinux.org).

## Requirements

- Go 1.23 or newer
- libalpm headers (`pacman` package) and a C compiler (cgo)

## Build and test

```sh
go build -o archloong .
go vet ./...
go test -race ./...
```

## Run

```sh
cp archloong.example.toml archloong.toml
# edit mirrors/database paths as needed
./archloong server
```

The configuration is looked up as `archloong.toml` in the current directory,
the executable directory, the user config directory and the system config
directory, in that order.

## Commands

| Command | Alias | Description |
|---|---|---|
| `server` | `s` | run the web server |
| `update` | `u` | update the package database and mirror list |
| `mirrors` | `m` | refresh the mirror list only |

## API

All endpoints are under `/api/v1`:

- `GET /mirrorlist/` – mirror list (text; JSON with `Accept: application/json`)
- `GET /version/` – latest ISO/livecd release information
- `GET /packages/` – package search and pagination (`q`, `repo`, `arch`, `page`, `sort`)
- `GET /package/` – one package by `id` or `repo`/`arch`/`name`
- `GET /package/files/` – file list of one package
- `GET /:repo/:arch/:name/download/` – redirect to a package mirror

`HEAD` is supported for all endpoints.
