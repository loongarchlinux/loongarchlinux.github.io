# archloong

Server-side REST API for [loongarchlinux.org](https://loongarchlinux.org).

## Requirements

- Go 1.23 or newer
- A C compiler (the SQLite driver uses cgo)

libalpm is no longer required: sync databases are parsed directly from the
gzip-compressed pacman repository files. The resulting binary links only libc
(glibc 2.34 or newer), so a binary built on Arch also runs on Ubuntu 22.04+.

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

`archloong.toml` is looked up in this order:

1. the current directory
2. the executable directory
3. `$XDG_CONFIG_HOME/archloong/archloong.toml` (usually `~/.config/archloong/`)
4. `$XDG_CONFIG_HOME/archloong/0.1/archloong.toml` (legacy path)
5. `/etc/archloong/archloong.toml`
6. `/etc/xdg/archloong/0.1/archloong.toml` (legacy path)

For a system service, keep the configuration in `/etc/archloong/archloong.toml`.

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
- `GET /package/` – one package by `id` or `repo`/`arch`/`name`; the response
  includes `requiredby`, computed from all dependency types and provided names,
  filtered by package architecture, version constraints (pacman `vercmp`) and
  duplicate testing entries, similar to archweb
- `GET /package/files/` – file list of one package
- `GET /:repo/:arch/:name/download/` – redirect to a package mirror

`HEAD` is supported for all endpoints.

## Caching

- Package and mirror endpoints send `Cache-Control: public, max-age=300`
  and a weak `ETag` derived from the database sync timestamp (or the mirror
  list hash), so revalidation is answered with `304 Not Modified` without
  querying SQLite.
- `/version/` is cached for 60 seconds in the browser, the upstream
  `version.yaml` is cached for 5 minutes in memory, and the last good copy is
  served if the mirrors are temporarily unreachable.
- Package file lists are cached in memory (64 MiB LRU) and persisted in
  SQLite (`file_caches`, gzip-compressed JSON), so a restart does not have to
  scan the multi-megabyte `*.files` archives again.
- SQLite runs in WAL mode with a busy timeout, so the daily update transaction
  does not block readers.

