# Running it

## Configuration

| Variable | Default | Meaning |
| :--- | :--- | :--- |
| `MT_ADDR` | `:8080` | Listen address |
| `MT_DB` | `morgentraining.db` (`/data/morgentraining.db` in the image) | SQLite file |
| `MT_TZ` | `Europe/Berlin` | Decides which day "today" is |

## Login

There is **none**: anyone who reaches the page or the API can change people and plans. Put it behind something that limits access.

## Health and metrics

`GET /healthz` is the liveness check. The service exposes no Prometheus metrics.

## Run and test locally

```bash
go run ./cmd/morgentraining serve -addr 127.0.0.1:8080 -db morgentraining.db
```

```bash
go test -race ./...
```

## Deploy, backup, releases

Each release publishes an image and a Helm chart. Run exactly one instance per database file; `morgentraining backup -db <file> <target>` copies it while it runs, and the chart does that nightly. Releases follow conventional commits, see **Container** in the [README](https://github.com/subpathdev/morgentraining/blob/main/README.md).
