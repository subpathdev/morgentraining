# Morgentraining

A short morning workout timer for the family: a sun ring that fills block by block, with tones, vibration, rests, and the screen kept on. Each person has their own plan and their own streak. One small Go service serves the page, a JSON API and an MCP endpoint, and keeps everything in a single SQLite file.

It is meant for a home network. With [login](#login) on, everybody signs in at your identity provider (OpenID Connect) and sees only their own person. Without it (the default) there is **no login**: anyone who can reach the service can pick any person and change people and plans, so put it behind something that limits access.

## Run locally

```bash
go run ./cmd/morgentraining serve -addr 127.0.0.1:8080 -db morgentraining.db
```

Open <http://127.0.0.1:8080>. On first start with an empty database, the plans and people in [`seed/`](seed) are loaded.

> The browser only keeps the screen on (Wake Lock API) on HTTPS pages or `localhost`. On a phone, serve it over HTTPS.

## Login

Set `MT_AUTH_MODE=oidc`. The service is the OpenID Connect client itself (authorization code with PKCE), so no proxy is needed. Register it as a **confidential client** with PKCE and give the service its secret; the home cluster does this. A public client (PKCE only, no secret) works too, for example with the local fake provider.

| Variable | Meaning |
| :--- | :--- |
| `MT_AUTH_MODE` | `none` (default) or `oidc` |
| `MT_OIDC_ISSUER` | the identity provider |
| `MT_OIDC_CLIENT_ID`, `MT_OIDC_CLIENT_SECRET` | the client and its secret (empty only for a public client) |
| `MT_PUBLIC_URL` | where the page is reached; register `<it>/auth/callback` as callback URL |
| `MT_OIDC_GROUP` | only members may sign in (default `private`) |
| `MT_ACCOUNTS` | `person=subject,…`: which account is which existing person |
| `MT_MCP_ADDR` | a second port with only `/mcp`, for gateways (below) |

**Who is who.** An account is the subject (`sub`) of the ID token, which never changes, unlike a user name. A person has at most one account. For people who existed before the login, set `MT_ACCOUNTS` to their subject; it is applied at every start, does nothing when already done, and refuses (the service doesn't start) to move a person or an account. A new account that signs in gets a new person, but only when every existing person has an account: until then sign-in is refused, so nobody starts over and leaves their history behind.

**What a signed-in person may do:** see and change their own person, record their own rounds, and read and change the plans and exercises, which everybody shares. `import` on the command line is not limited.

Sessions last 30 days and are kept in the database (only a hash of the cookie). The group is checked at sign-in, so removing someone from the group takes effect when their session ends; delete the rows of the `session` table to end all of them now.

**MCP clients** can't use the web login. A gateway checks their token and passes the subject on:

```mermaid
flowchart LR
    client["Claude"] -->|token or key| gateway["gateway"]
    gateway -->|"X-Authenticated-Subject"| port["/mcp on MT_MCP_ADDR"]
    browser["browser"] -->|session cookie| web["page, /api, /mcp on MT_ADDR"]
```

The service trusts that header **only on the `MT_MCP_ADDR` port** and ignores it elsewhere. Whoever can connect to that port is any account, so only the gateways may reach it (NetworkPolicy), and the gateway must overwrite a header the client sent. An account that is no person yet gets a tool error asking it to sign in on the page once.

To try the login on your machine, without a real provider:

```bash
go run ./cmd/fakeidp
```

```bash
MT_AUTH_MODE=oidc MT_OIDC_ISSUER=http://127.0.0.1:9100 MT_OIDC_CLIENT_ID=morgentraining MT_PUBLIC_URL=http://127.0.0.1:8080 MT_ACCOUNTS=jan=local-jan go run ./cmd/morgentraining serve -addr 127.0.0.1:8080 -db morgentraining.db
```

## Managing people and plans

The page **Verwalten** (`/verwalten.html`, linked from the start page and next to "Wechseln") is for adding people and changing their name, language and plan, and for editing plans:
- change blocks and steps (exercise, seconds, own name), reorder or delete them
- add exercises to the shared library
- start a new plan from an existing one

It talks to the server through the MCP tools at `/mcp` (see [MCP](#mcp)), not the REST API. Saving a changed plan creates a new version; saving without a change does nothing. With login on it shows only your own person (plans are shared); without, anyone who can reach it can change people and plans. Its labels are German; error messages from the server are English.

## Plans

A plan is a list of **blocks** (one item in the list and one segment of the ring). Each block has **steps** that point to exercises in a shared library. Exercise kinds: `exercise`, `rest` (a short break inside a block) and `breath` (shows breathe in / breathe out). Names and cues are given per language (`de`, `en`, …), and each person sees their own language, falling back to German, then English.

See [`seed/plan-morgen-5.yaml`](seed/plan-morgen-5.yaml) for the format. To change a plan, edit the YAML and import it, or use the API (`GET` and `PUT /api/plans/{key}`, the same structure as JSON):

```bash
morgentraining import -db morgentraining.db my-plan.yaml   # or: go run ./cmd/morgentraining import …
```

- Changed content saves a **new plan version**. Unchanged content is a no-op.
- Saved versions never change. Every finished round points to the version it used, so history stays exact when the routine grows.
- People follow the newest version of their assigned plan.

People and their plans live in a people file ([`seed/people.yaml`](seed/people.yaml)). A changed `plan:` applies from the day of the import. Importing never deletes anyone.

To add or change one person without a file, use the API (same rules as the import; `201` means added, `200` updated):

```bash
curl -X PUT http://127.0.0.1:8080/api/people/mariana \
  -H 'Content-Type: application/json' \
  -d '{"name":"Mariana","language":"en","plan":"morgen-5"}'
```

## Data model

```mermaid
classDiagram
    direction LR
    Plan "1" *-- "1..*" PlanVersion
    PlanVersion "1" *-- "1..*" Block
    Block "1" *-- "1..*" Step
    Step "0..*" --> "1" Exercise
    Person "1" --> "0..*" Assignment
    Assignment "0..*" --> "1" Plan
    Person "1" --> "0..*" Round
    Round "0..*" --> "1" PlanVersion
```

Schema: [`internal/sqlite/schema.sql`](internal/sqlite/schema.sql), and [`schema_v2.sql`](internal/sqlite/schema_v2.sql) for the login (a column for the person's account and the web sessions). An older database is upgraded at start; the upgrade only adds.

## API

The API is described in [`api/openapi.yaml`](api/openapi.yaml) (OpenAPI 3.0), and the running service serves it at `/openapi.yaml`. The spec is the source of truth, built **spec-first**:

- [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) generates the Go types and a typed server interface for `net/http` (package [`internal/httpapi/oapi`](internal/httpapi/oapi), generated code only). The handlers implement that interface, so the code can't offer an endpoint or response the spec doesn't have.
- Every API request is validated against the spec before it reaches a handler (unknown fields, wrong types or formats give `400` with a JSON error).
- The API tests also check every response against the spec, so the code can't drift from it.

After changing the spec, regenerate and test:

```bash
go generate ./... && go test ./...
```

| Method and path | What it does |
| :--- | :--- |
| `GET /api/me` | The signed-in person (`404` without login) |
| `GET /api/people` | People to choose from (with login: only you) |
| `PUT /api/people/{key}` | Add a person, or change their name, language or plan |
| `GET /api/plans` | All plans with their newest version and length |
| `GET /api/plans/{key}` | The newest version of a plan, in the form it is edited in |
| `PUT /api/plans/{key}` | Create a plan or save a new version (same rules as the import) |
| `GET /api/people/{key}/today?date=YYYY-MM-DD` | Today's plan for that person (in their language) and their stats |
| `POST /api/people/{key}/rounds` | Record a round |
| `GET /healthz` | Liveness |

If the server can't be reached when a round ends, the page keeps the round in the browser and sends it on the next load.

## MCP

The service is also an [MCP](https://modelcontextprotocol.io) server at `/mcp` (Streamable HTTP, JSON responses, stateless: every call is checked on its own). It offers the same capabilities as the REST API as task-shaped tools, for Claude and other agents and for the Verwalten page. It is an experiment with MCP as a first-class transport: the Verwalten page uses only MCP, the training page still uses REST, and REST stays until a follow-up decision.

| Tool | What it does |
| :--- | :--- |
| `list_people` | Everyone, with their language and the plan they follow on a day |
| `update_person` | Add a person, or change their name, language or plan |
| `list_plans` | All plans with their newest version and length |
| `get_plan` | The newest version of a plan, in the form `update_plan` takes |
| `update_plan` | Create a plan or save a new version (same rules as the import) |
| `list_exercises` | The exercise library shared by all plans |
| `today_plan` | A person's plan for a day, in their language, with their stats |
| `log_round` | Record a round |
| `streak` | A person's streak, total days and whether the day is done |

The contract is [`api/mcp-tools.json`](api/mcp-tools.json), the `tools/list` result with every tool's name, description and input and output schema. The schemas come from the wire types in [`internal/mcpapi`](internal/mcpapi), and a test fails when the registered tools differ from the file. After an intended change, regenerate it and review the diff:

```bash
go test ./internal/mcpapi -run TestToolsMatchSnapshot -update
```

The server checks every input against the tool's input schema and every output against its output schema. A broken rule or an unknown key is a tool error (`isError: true`) with the same message the REST API gives; other failures are logged and reported as `internal error`. Each call is logged with its tool name and duration. Browser requests from other origins are refused. With login on, `/mcp` needs the session cookie; other clients go through a gateway ([Login](#login)).

Try it with [MCP Inspector](https://github.com/modelcontextprotocol/inspector) (transport "Streamable HTTP", URL `http://127.0.0.1:8080/mcp`):

```bash
npx @modelcontextprotocol/inspector
```

## Code layout

```mermaid
flowchart LR
    main["cmd/morgentraining"] --> httpapi
    main --> sqlite
    main --> importer
    main --> mcpapi
    main --> auth
    auth["internal/auth"] -->|"Directory interface"| training
    sqlite -->|"implements SessionStore"| auth
    mcpapi["internal/mcpapi"] -->|"Domain interface"| training
    importer["internal/importer"] -->|"PlanStore interface"| training
    importer --> planfile
    httpapi["internal/httpapi"] --> oapi["internal/httpapi/oapi"]
    httpapi -->|"Domain interface"| training
    planfile["internal/planfile"] --> training
    sqlite["internal/sqlite"] -->|"implements Repository"| training["internal/training"]
```

| Package | What it does |
| :--- | :--- |
| [`internal/training`](internal/training) | The domain: people, versioned plans, rounds, streaks. Types such as `Date` and `StepKind`, the rules as plain functions, and `Service` with the use cases. It defines the `Repository` interface it needs (with `PlanCatalog` for reading plans composed in) and knows nothing about HTTP, YAML or SQL. |
| [`internal/sqlite`](internal/sqlite) | `Open` returns a `sqlite.DB` interface (`training.Repository` plus `Backup` and `Close`); the implementation is unexported. Migrations, transactions, backup. Its own row and column types in `rows.go` define what is stored. |
| [`internal/auth`](internal/auth) | Who is calling: the web login (OpenID Connect) with its sessions, and the gateway header. It puts the signed-in person into the request's context. `training.Restrict` then limits the use cases to that person. [`fakeidp`](internal/auth/fakeidp) is the provider for tests and [`cmd/fakeidp`](cmd/fakeidp). |
| [`internal/planfile`](internal/planfile) | Reads the plan and people YAML files into domain values. Unknown fields are an error. |
| [`internal/importer`](internal/importer) | Turns plan and people files into service calls, for the `import` command and for seeding an empty database. Depends on a small `PlanStore` interface. |
| [`internal/httpapi`](internal/httpapi) | HTTP handlers. They depend only on the `Domain` interface (the small `Trainer`, `PeopleEditor` and `PlanEditor` interfaces composed) and map between domain and wire types. |
| [`internal/httpapi/oapi`](internal/httpapi/oapi) | Generated from the spec. Not edited by hand. |
| [`internal/mcpapi`](internal/mcpapi) | MCP tools over Streamable HTTP. Like `httpapi`, it depends only on its own `Domain` interface (`Trainer`, `PeopleEditor`, `PlanEditor`) and maps between domain and its own wire types (`wire.go`), whose JSON schemas are the published contract. |
| [`cmd/morgentraining`](cmd/morgentraining) | Wiring: an `app` struct holds the parts, and `serve`, `import` and `backup` are its methods. `/mcp` goes to `mcpapi`, `/auth/` to `auth`, everything else to `httpapi`. |

Two rules keep the layers independent:

- **Each outer layer owns its types and maps them.** The HTTP JSON types (`oapi`), the MCP wire types (`mcpapi`), the YAML documents (`planfile`) and the database rows (`sqlite/rows.go`) are separate types with explicit mapping to and from the domain. The API, the file format and the stored format can each change without touching the domain, and the other way round. The domain types are the shared core and are not copied.
- **Layers talk through interfaces.** The consumer defines what it needs: `httpapi.Trainer`, `httpapi.PeopleEditor`, `httpapi.PlanEditor`, the interfaces of the same names in `mcpapi`, and `importer.PlanStore` (implemented by `training.Service`) and `training.Repository`. An implementation package can export an interface that embeds those and keep its struct unexported, like `sqlite.DB`, so nothing outside depends on its internals. A new capability gets a new or composed interface rather than growing an existing one.

Tests follow the same split: pure rules are table-tested; handlers, tools and the importer are tested against fakes (with every HTTP response checked against the spec and every tool output against its schema); the stored format is pinned in the SQLite tests; the service is tested against a real SQLite file, and end-to-end tests wire everything together, over REST and over MCP.

## Container

```bash
docker build -t morgentraining .
docker run -p 8080:8080 -v morgentraining:/data morgentraining
```

Settings (environment): `MT_ADDR` (default `:8080`), `MT_DB` (`/data/morgentraining.db` in the image), `MT_TZ` (`Europe/Berlin`, used for "today" when the page doesn't send a date), and those of the [login](#login). The image runs as uid 65532, so the volume must be writable for that user.

Released images are on `ghcr.io/subpathdev/morgentraining:<version>`, and a Helm chart with the same version on `oci://ghcr.io/subpathdev/charts/morgentraining` ([`charts/morgentraining`](charts/morgentraining), settings in its [`values.yaml`](charts/morgentraining/values.yaml)). The chart runs one pod with the database on a volume that is kept when the release is uninstalled, a nightly backup into that volume (7 days, by weekday), and optionally an HTTPRoute and alerts.

Releases are automatic. Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/) (`type(scope): summary`), and CI checks every commit a PR adds. On each push to `main`, [svu](https://github.com/caarlos0/svu) works out the next version from the commits since the last tag:

| Commit | Release |
| :--- | :--- |
| `feat: …` | minor (0.3.0 → 0.4.0) |
| `fix: …` | patch (0.3.0 → 0.3.1) |
| `perf:`, `docs:`, `ci:`, `chore:`, `refactor:`, `test:`, `build:`, `style:`, `revert:` | none (use `fix:` for a change users should get) |
| `feat!: …` or a `BREAKING CHANGE:` footer | major, but a minor bump while the version is 0.x |

If there is a new version, CI pushes the image, then the chart, then creates the tag and the GitHub release. Merge PRs with a merge commit (or make the squash message conventional), because svu reads the commit messages on `main`.

The home cluster runs it from `clusters/smart-home/morgentraining` in `subpathdev/smart-home`, where Renovate opens a PR for each new version.

Check the chart after changing it (CI does the same):

```bash
helm lint charts/morgentraining -f charts/morgentraining/ci-values.yaml
helm template test charts/morgentraining -f charts/morgentraining/ci-values.yaml
```

Run exactly **one** instance per database file. Back up with a consistent copy while it runs:

```bash
morgentraining backup -db /data/morgentraining.db /backup/morgentraining-$(date +%F).db
```

## Development

```bash
go generate ./...   # only after changing api/openapi.yaml
go vet ./... && go test ./...
```

## License

Apache 2.0, see [LICENSE](LICENSE).
