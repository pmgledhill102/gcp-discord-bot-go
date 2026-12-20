# Discord Bot Go - GCP Serverless

## Overview

This a Go/GCP implementation of a Discord Bot Interaction Endpoint, that copies any requests
made onto a Pub/Sub queue, then returns a success response. It can be deployed in a serverless
fashion into Cloud Functions or Cloud Run.

It is ideally suited for low volume and low (zero) cost scenarios.

### Usage

- Create Pub-Sub Topic
- Deploy Service
- Configure Discord by setting the `INTERACTIONS ENDPOINT URL` value in the Discord App developers portal
  to the value of the Cloud Run endpoint with `/handleDiscordMessage` for example:
  `https://europe-west2-project-id.cloudfunctions.net/discord-bot/handleDiscordMessage`

The Cloud Functions deployment below is the shortest path to a working bot. For a Cloud Run
deployment — and for the service settings that decide whether a cold start lands inside
Discord's 3 second deadline — see [Deploying to Cloud Run](#deploying-to-cloud-run).

```sh
# Public key signature from the Discord Apps Portal
export PUBLIC_SIG_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0

# Name of your GCP project
export PUBSUB_PROJECT_ID=gaming-project

# Name of the Pub Sub Topic to publish messages to
export PUBSUB_TOPIC_NAME=discord-ops

# Create the PubSub Topic
gcloud pubsub topics create ${PUBSUB_TOPIC_NAME}

# Create the Cloud Function
gcloud functions deploy discord-bot \
  --entry-point handleDiscordMessage \
  --runtime go125 \
  --trigger-http \
  --region europe-west2 \
  --gen2 \
  --allow-unauthenticated \
  --set-env-vars PUBLIC_SIG_KEY=${PUBLIC_SIG_KEY},PUBSUB_PROJECT_ID=${PUBSUB_PROJECT_ID},PUBSUB_TOPIC_NAME=${PUBSUB_TOPIC_NAME}
```

### Discord Bots - WebSockets vs. WebHooks

Discord Bots can be implemented one of 2 ways:

- __Web Sockets__.
The Discord Bot has a daemon that runs constantly with a WebSocket connection to the Discord
servers. Any interaction requests are sent over this existing connection. This provides a highly
scalable, efficient and responsive mechanism, and is ideally suited for high volumes of requests.
The connection is a pull mechanism, where the daemon is started and a connection initiated with
the Discord servers.

- __Interaction Endpoint (WebHooks)__.
Discord is provided with an Interaction Endpoint URL. When an interaction occurs a new HTTP request
is made to this endpoint with the request details. There is effectively a WebHook mechanism, with
the downsides being an inside in the overhead per request, and higher latency of requests.

### Serverless and WebHooks

Implementing a WebHook interaction pattern using a serverless compute PaaS offering is ideal for
low cost use-cases. Rather than having to host (and pay for) a daemon running 24x7 on a virtual
machine or within a managed container where you will have to pay per-hour of up-time, with a
serverless compute option you will just have to pay for each interaction.

### Discord and the 3 second problem

When calling Interaction Endpoints, Discord has a time-limit of 3 seconds for the endpoint
to return a response. After the initial response, the Discord Bot can subsequently provide an
updated message to display on the client, but the initial response must be within 3 seconds.

This can cause problems with WebHooks implemented using Serverless PaaS services. All
serverless PaaS services exhibit a problem known as 'cold starts'. This is the where the first
call to a service after a period of time, will take longer to execute - as the execution
environment has to be prepared, and the function initialised. This can easily cause the function
to take longer than the allowed 3 seconds to respond.

This highlights a constraint of most serverless PaaS offering - where once a response has
been sent to the requester, the processing of the function is suspended. This prevents any
use of additional threads to continue the processing and send the follow-up message

For this reason - this bot implementation simply copies the received request to a Pub/Sub
queue, and then returns the acknowledgement.

Picking a fast language gets you most of the way there. The rest is deployment configuration,
and the platform defaults are not on your side — see
[Deploying to Cloud Run](#deploying-to-cloud-run).

### Optimising Language

Cold starts are more of a problem in some languages than others. Those compiled to a native
binary start fastest; those that load a large runtime or interpret their code take longest, and
tend to ship larger images that take longer to pull.

The figures below are this repository's own handler and faithful ports of it, measured on Cloud
Run in November 2026. Every service did the full job a real interaction does: verify the Ed25519
signature, publish to a real Pub/Sub topic and wait for the acknowledgement, then return the
deferred response. Each was deployed with the settings in [`deploy/service.yaml`](deploy/service.yaml)
(gen1, startup CPU boost, 1 vCPU, 512 MiB, scale to zero) in europe-west2.

Discord gives up at 3 seconds, so the slowest cold start matters more than the typical one. The
table is ordered by it.

| Implementation                      | Cold, worst | Cold, median | Warm, median | Warm, worst | Image  |
| ----------------------------------- | ----------: | -----------: | -----------: | ----------: | -----: |
| Rust, REST publish                  |      528 ms |       392 ms |        22 ms |      427 ms |  14 MB |
| __Go (this repository)__            |  __835 ms__ |       609 ms |        42 ms |      854 ms |   8 MB |
| Rust, official Pub/Sub client       |      922 ms |       470 ms |        40 ms |      629 ms |  14 MB |
| .NET 10, Native AOT                 |    1,943 ms |     1,465 ms |        46 ms |      809 ms |  18 MB |
| Node.js 26                          |    1,959 ms |     1,657 ms |        49 ms |      741 ms |  69 MB |
| Java 25, GraalVM native image       |    2,843 ms |     2,030 ms |        38 ms |      699 ms |  50 MB |
| .NET 10                             |    3,344 ms |     2,968 ms |        56 ms |      610 ms |  57 MB |
| Java 25, JVM with AOT cache         |    3,979 ms |     3,241 ms |        46 ms |      743 ms | 132 MB |
| Java 25, JVM                        |    5,024 ms |     3,625 ms |        48 ms |      424 ms | 120 MB |
| Python 3.15                         |    5,368 ms |     4,933 ms |        47 ms |      283 ms |  76 MB |
| Java 25, Spring Boot 4              |    7,988 ms |     6,941 ms |        42 ms |       89 ms | 139 MB |

Times are server-side, from Cloud Run's request log, so they exclude the caller's network path;
Discord's own round trip comes on top. Five cold requests and 25 warm ones per implementation, each
cold request after at least 20 minutes idle and confirmed against the log as the first request a new
instance served. "Worst" is the slowest of those, not a percentile: five samples cannot give a tail,
so read it as a floor on how bad a cold start can be.
Method, caveats, what each port took to build, and the Rust dependency audit:
[`docs/language-comparison.md`](docs/language-comparison.md).

What the numbers say:

- __Go and Rust are the only options with real headroom__ inside Discord's 3 seconds: even their
  slowest cold start left more than two seconds spare. Rust is a little quicker, but at this scale
  the difference is a hundred or two milliseconds, not a reason to switch.
- __Native compilation helps the managed runtimes but does not close the gap.__ GraalVM and .NET
  Native AOT cut their JVM or JIT cold start by roughly half, and still land at 1.5–2 seconds once
  the Pub/Sub client's own start-up is counted. GraalVM's slowest came within 0.2 seconds of the
  deadline before any network time, and .NET's JIT build went over it.
- __Python and Spring Boot miss the deadline on their own__, before Discord's network leg.
- __Warm, the language barely matters.__ Typical warm requests take 20–60 ms, almost all of it the
  Pub/Sub round trip. About one in eight took longer, up to 0.85 seconds, in every language and
  always on an instance that was already serving. That points at the shared parts, the publish or
  CPU throttling between requests, rather than any runtime, and it stays well inside the deadline.

The table this replaces was a Cloud Functions dummy function measured several years earlier. The
archived [discord-bot-test-suite](https://github.com/pmgledhill102/discord-bot-test-suite) ran a
wider Cloud Run comparison, but most of its implementations published to Pub/Sub only against an
emulator, and after responding, so its cold starts left out the most expensive part of the request.

### Minimal Execution

To ensure the execution time is kept to a minimum the code just does 3 things:

- __Validate Signature__.
  Each request made by the Discord Servers to the Bot has a signature. It is a security
  requirement that this signature is validated with every request.

- __Add message to Queue__.
  The request body is posted to a Pub/Sub queue for processing.

- __Success response__.
  An `InteractionResponseDeferredChannelMessageWithSource` response type is sent back to the Discord
  servers. This indicates that the request has been received, and let's Discord that the Bot will
  send a further message in the future with the actual message to display to the user.

## Using it as a library

```sh
go get github.com/pmgledhill102/gcp-discord-bot-go
```

The package exports an `http.Handler`, so it drops into any router or middleware stack:

```go
package main

import (
    "context"
    "log"
    "net/http"

    discordbot "github.com/pmgledhill102/gcp-discord-bot-go"
)

func main() {
    ctx := context.Background()

    h, err := discordbot.New(ctx, discordbot.Config{
        PublicKey: "0123…", // hex, from the Discord developer portal
        ProjectID: "my-project",
        TopicName: "discord-ops",
    })
    if err != nil {
        log.Fatal(err)
    }
    defer h.Close()

    http.Handle("/interactions", h)
    log.Fatal(http.ListenAndServe(":8080", nil))
}
```

Whatever path you mount it on is the interactions endpoint URL to register with Discord.

`discordbot.ConfigFromEnv()` reads the same variables the deployable uses, also exported as
constants, and names every required one that is missing rather than only the first.

| Variable | Required | Meaning |
| -------- | -------- | ------- |
| `PUBLIC_SIG_KEY` | Yes | The application's public key from the Discord developer portal, hex encoded |
| `PUBSUB_PROJECT_ID` | Yes | Google Cloud project that owns the topic |
| `PUBSUB_TOPIC_NAME` | Yes | Pub/Sub topic interactions are published to |
| `EPHEMERAL_COMMANDS` | No | Commands whose deferred acknowledgement is ephemeral; see below |

### Ephemeral acknowledgements

By default every application command is acknowledged with a public deferred reply,
`{"type":5}`. Discord fixes a reply's visibility at that acknowledgement: whatever the
consumer later writes to `@original` is seen by the whole channel, and cannot be made private
afterwards. Because this service is the only part of the system that answers Discord inside
its 3 seconds, a consumer that wants a private reply has to ask for it here.

`EPHEMERAL_COMMANDS` (`Config.EphemeralCommands` in the library) is a comma-separated list of
commands to acknowledge with `{"type":5,"data":{"flags":64}}` instead. Only the person who ran
the command sees the reply, and the consumer's edits of `@original` and its follow-ups inherit
that. Each entry is either:

- `name`, a top-level command, matching `/name` with any subcommand or none; or
- `name subcommand`, matching only that subcommand, so `dfc stats` does not match
  `/dfc status`.

```sh
EPHEMERAL_COMMANDS="dfc stats,dfc-dev stats"
```

Commands are matched by name rather than by ID, because IDs differ between applications (a
production and a dev bot, say) and names do not. Subcommand groups (`/a group sub`) are not
supported, so an entry is at most two words. An empty entry or one of three or more words is
a configuration error, which `New` returns at startup, so a typo fails the deploy rather than
silently making a private reply public. Unset or empty, every acknowledgement is public, as it
always was.

The caller's credentials need `roles/pubsub.publisher` on the topic. The public key verifies
signatures rather than creating them, so it is not a secret.

### What the handler promises

| Condition | Response |
| --------- | -------- |
| Invalid or missing signature | `401` — [required by Discord](https://docs.discord.com/developers/interactions/overview), which sends invalid signatures as a routine check |
| Malformed body | `400` |
| Interaction type other than `PING` or an application command | `400` |
| Pub/Sub publish failure | `500` |
| `PING` | `200`, `Pong` |
| Application command | `200`, deferred acknowledgement, body published verbatim to the topic |
| Application command listed in `EPHEMERAL_COMMANDS` | As above, but the acknowledgement is ephemeral |

Two properties the endpoint depends on, both covered by tests:

- __Importing the package has no side effects.__ It reads no environment and opens no
  connections until you call `New`. Configuration problems are returned as errors.
- __Nothing on the request path calls `log.Fatalf`, `os.Exit` or `panic`.__ The endpoint is
  necessarily reachable without authentication, because Discord cannot present a Google
  identity, so exiting on bad input would hand anyone a way to kill the process.

## Deploying to Cloud Run

Cloud Run is the better home for this bot. It is the same infrastructure that runs Cloud
Functions gen2 underneath, but it exposes the service settings that decide whether a cold
start lands inside Discord's 3 second deadline.

Those settings are the whole point of this section. The Cloud Run defaults are tuned for a
service with steady traffic; a Discord interactions endpoint is the opposite — idle for
hours, then a single request with a hard 3 second budget. Left at their defaults, the bot
works fine while you are testing it and intermittently shows
`The application did not respond` once real traffic goes quiet enough for instances to be
reclaimed.

A ready-to-edit service definition carrying all of them is in
[`deploy/service.yaml`](deploy/service.yaml).

### Prerequisites

The topic, and a dedicated service account that can publish to it. The default compute
service account would work and is over-privileged; this is two commands:

```sh
gcloud pubsub topics create ${PUBSUB_TOPIC_NAME}

gcloud iam service-accounts create discord-bot \
  --display-name "Discord interactions endpoint"

gcloud pubsub topics add-iam-policy-binding ${PUBSUB_TOPIC_NAME} \
  --member="serviceAccount:discord-bot@${PUBSUB_PROJECT_ID}.iam.gserviceaccount.com" \
  --role=roles/pubsub.publisher
```

Add `--service-account discord-bot@${PUBSUB_PROJECT_ID}.iam.gserviceaccount.com` to the
deploy commands below; `deploy/service.yaml` already names it.

### Build and deploy

Three routes. The first deploys a released image and is the one to reach for in anything you
intend to keep; the other two build from source with Google Cloud buildpacks and are what you
want while iterating on the code. They differ in one way that matters operationally: the URL
path Discord has to be given.

__From the published image.__ A `v*` tag here publishes
`ghcr.io/pmgledhill102/gcp-discord-bot-go` to GHCR — see
[Releases and versioning](#releases-and-versioning). Cloud Run pulls public images from GHCR
directly, so there is nothing to build:

```sh
gcloud run deploy discord-bot \
  --image ghcr.io/pmgledhill102/gcp-discord-bot-go:1.0.0 \
  --region europe-west2 \
  --allow-unauthenticated \
  --execution-environment gen1 \
  --cpu-boost \
  --cpu-throttling \
  --cpu 1 \
  --memory 512Mi \
  --min-instances 0 \
  --max-instances 2 \
  --timeout 30 \
  --set-env-vars PUBLIC_SIG_KEY=${PUBLIC_SIG_KEY},PUBSUB_PROJECT_ID=${PUBSUB_PROJECT_ID},PUBSUB_TOPIC_NAME=${PUBSUB_TOPIC_NAME}
```

Interactions endpoint URL: `https://<service-url>/handleDiscordMessage`. The image sets no
`FUNCTION_TARGET`, so the framework serves the handler at its own path rather than at the root.

This is the only one of the three routes where what is running has a name that identifies the
code inside it. The two below build from whatever source happens to be checked out, which is
exactly what you want in a tight edit-deploy loop and exactly what you do not want in
production.

Two caveats on pulling from GHCR. Cloud Run caches public GHCR images for up to an hour, so a
re-pushed tag does not take effect immediately — one more reason releases are immutable
versions rather than a moving `latest`. And Google recommends fronting an external registry
with an [Artifact Registry remote
repository](https://cloud.google.com/artifact-registry/docs/repositories/remote-overview) for
availability; the direct pull is fine for a bot that redeploys on a merged Dependabot PR, but
if a GHCR outage during a deploy is unacceptable, that is the fix.

__As a Cloud Run function.__ The buildpack sets `FUNCTION_TARGET`, and the functions framework
then serves that one handler at the service root:

```sh
gcloud run deploy discord-bot \
  --source . \
  --function handleDiscordMessage \
  --region europe-west2 \
  --allow-unauthenticated \
  --execution-environment gen1 \
  --cpu-boost \
  --cpu-throttling \
  --cpu 1 \
  --memory 512Mi \
  --min-instances 0 \
  --max-instances 2 \
  --timeout 30 \
  --set-env-vars PUBLIC_SIG_KEY=${PUBLIC_SIG_KEY},PUBSUB_PROJECT_ID=${PUBSUB_PROJECT_ID},PUBSUB_TOPIC_NAME=${PUBSUB_TOPIC_NAME}
```

Interactions endpoint URL: `https://<service-url>/`

__As a plain container__, built from `cmd/main.go`:

```sh
gcloud run deploy discord-bot \
  --source . \
  --set-build-env-vars GOOGLE_BUILDABLE=./cmd \
  --region europe-west2 \
  --allow-unauthenticated \
  --execution-environment gen1 \
  --cpu-boost \
  --cpu-throttling \
  --cpu 1 \
  --memory 512Mi \
  --min-instances 0 \
  --max-instances 2 \
  --timeout 30 \
  --set-env-vars PUBLIC_SIG_KEY=${PUBLIC_SIG_KEY},PUBSUB_PROJECT_ID=${PUBSUB_PROJECT_ID},PUBSUB_TOPIC_NAME=${PUBSUB_TOPIC_NAME}
```

The repository root is `package discordbot` — a library, not a `main` — so the Go buildpack
has to be told where the entry point is, which is what `GOOGLE_BUILDABLE` does. With no
`FUNCTION_TARGET` set, the framework serves every registered function at its own path, so the
interactions endpoint URL is `https://<service-url>/handleDiscordMessage`.

Whichever route you take, the URL registered in the Discord developer portal has to match.
A mismatch fails as a 404 during Discord's `PING` validation, not as anything that mentions
paths.

### Applying the tuned settings from YAML

`deploy/service.yaml` carries every setting below with its reasoning inline. Edit the project
ID, region and image version, then:

```sh
gcloud run services replace deploy/service.yaml --region europe-west2
```

`replace` is declarative and full-fidelity: anything absent from the file is removed from the
service. That is the point — it is the whole configuration in one reviewable place — but it
means a hand-tweak made in the console disappears on the next apply.

Then make the service publicly invocable, which `replace` cannot do because IAM is not part
of the service spec:

```sh
gcloud run services add-iam-policy-binding discord-bot \
  --region europe-west2 \
  --member=allUsers \
  --role=roles/run.invoker
```

Discord cannot present a Google identity, so there is no authenticated option here. The
Ed25519 signature check in the handler is the security boundary, which is why the bot verifies
every request before doing anything else with it.

### The settings that matter

| Setting | Value | Effect on the 3 second budget |
| ------- | ----- | ----------------------------- |
| `run.googleapis.com/startup-cpu-boost` | `'true'` | Extra CPU while the instance starts |
| `run.googleapis.com/execution-environment` | `gen1` | Faster scale-from-zero than gen2 |
| `startupProbe` | *absent* | Default TCP probe passes the moment the port binds |
| `run.googleapis.com/cpu-throttling` | `'true'` | No latency effect; stops the bill going always-on |
| `autoscaling.knative.dev/minScale` | `'0'` | Zero cost, and every cold start you have |
| `timeoutSeconds` | `30` | Discord gave up at 3; longer only keeps doomed instances alive |
| `cpu` / `memory` | `1` / `512Mi` | Past the knee for this workload |

__Startup CPU boost.__ Allocates extra CPU during startup and for 10 seconds afterwards, billed
only while starting. `gcloud run deploy` enables it by default on new services, but a YAML
service definition that omits the annotation is relying on a default that is not yours to
assume — state it explicitly. It is the cheapest latency you will ever buy.

__First generation execution environment.__ gen1 is gVisor; gen2 is a Linux microVM with better
CPU and network performance, full Linux syscall compatibility, and a 512 MiB memory floor.
Google's own guidance is gen1 for services that are sensitive to cold starts and scale from
zero frequently, gen2 for steady traffic that can absorb what the documentation calls
"somewhat slower cold starts". This handler verifies a signature and publishes one Pub/Sub
message; there is nothing in it that a microVM makes faster, and the quicker scale-from-zero
is exactly what the deadline is asking for.

__No explicit startup probe.__ This is the counter-intuitive one, and the one most likely to be
"fixed" by a well-meaning reviewer. Cloud Run's default is a TCP check that succeeds as soon
as the container binds its port. Adding an HTTP startup probe on `/health` does not make
startup safer — it makes it slower. An explicitly configured probe retries at `periodSeconds`
granularity, and the minimum is 1 second, so a container that is not quite listening at the
first attempt waits a full second for the second attempt. That is a third of Discord's entire
budget spent waiting to be asked again.

The default probe is accurate here as well as fast: `init()` reads the configuration and
builds the Pub/Sub client, and only then does `main` start listening. An open port genuinely
means ready. If you manage this in Terraform, note that `startup_probe` is `Optional+Computed`
— removing the block later is a no-op rather than a revert, so it has to stay absent rather
than be deleted.

__CPU throttling / request-based billing.__ `cpu-throttling: 'true'` allocates CPU only while a
request is in flight. Left unset, Cloud Run allocates and bills CPU for the instance's entire
lifetime. That reads like a cost footnote and it is not: combine always-allocated CPU with
anything that keeps instances alive — an uptime check, a warming ping, a monitoring prober —
and "lifetime" means around the clock. On the Discord ops bot these settings came from, that
combination cost roughly £10 in three weeks for one small service that was supposed to be
free.

`minScale: 0` does not save you from this. Nothing scales to zero while a prober is
knocking every 50 seconds.

__Scaling.__ `minScale: 0` is the design: pay nothing while idle. It is also the source of every
cold start you have. `minScale: 1` makes the 3 second problem disappear completely, and takes
the near-zero cost with it. That is a legitimate trade — a bot that matters more than a few
pounds a month should probably make it — but make it deliberately rather than drifting into
it. `maxScale` is a blast-radius cap, not a capacity plan.

### Things that look like fixes and are not

- __Scheduled warming pings.__ Cloud Scheduler hitting the service every few minutes is
  `minScale: 1` with extra moving parts and no guarantee: Cloud Run can still reclaim the
  instance between pings, so you pay for warmth and still cold-start occasionally. If a warm
  instance is worth paying for, buy it directly with `minScale`.
- __Uptime checks used as keep-warm.__ Google probes from several geographic locations at once,
  so a 300 second period is a request roughly every 50 seconds. That is a keep-warm dressed as
  a health check, with the billing consequence described above. Set the period to match the
  question you are actually asking — 15 minutes is ample for "is this reachable at all".
- __An HTTP `/health` startup probe.__ Costs latency, buys nothing here. See above.
- __More CPU or memory.__ Cold start on this workload is dominated by container start and Go
  runtime initialisation, not by the handler's own work. 1 vCPU and 512 MiB with boost enabled
  is already past the point of diminishing returns.

### If you stay on Cloud Functions

Cloud Functions gen2 is Cloud Run underneath, so the same settings apply — but
`gcloud functions deploy` does not expose `--cpu-boost` or `--execution-environment`. Reach
them through the backing Cloud Run service:

```sh
gcloud run services update discord-bot \
  --region europe-west2 \
  --execution-environment gen1 \
  --cpu-boost \
  --cpu-throttling
```

Check that the settings survived the next `gcloud functions deploy`; the two APIs manage the
same underlying resource and only one of them knows about these fields.

## Releases and versioning

Pushing a `v*` tag runs [`.github/workflows/release.yml`](.github/workflows/release.yml),
which builds [`Dockerfile`](Dockerfile) for `linux/amd64` and `linux/arm64`, checks the image
actually starts and serves, and pushes it to
`ghcr.io/pmgledhill102/gcp-discord-bot-go`. The package is public, so its tags can be listed
without authenticating — which is what lets a consumer's Dependabot see that a new version
exists.

The git tag carries a `v` and the image tag does not, following the usual registry
convention:

| Git tag | Image |
| ------- | ----- |
| `v1.0.0` | `ghcr.io/pmgledhill102/gcp-discord-bot-go:1.0.0` |

__There is deliberately no `latest`__, and no floating major or major-minor tag either — no
`1`, no `1.0`. A tag that moves
lets a consumer's image reference stay unchanged while the code underneath it changes, which
is the exact failure this repo publishes an image to avoid: a deployed revision whose
identifier tells you nothing about what is in it. Name a version; let Dependabot propose the
next one.

### Cutting a release

Releases are cut by [release-please](https://github.com/googleapis/release-please), from
[`.github/workflows/release-please.yml`](.github/workflows/release-please.yml). Nobody types a
version number or pushes a tag:

1. Every push to `main` updates one open __release pull request__, titled
   `chore(main): release X.Y.Z`. It proposes the next version, worked out from the commit
   messages since the last release, and adds their entries to `CHANGELOG.md` (which the first
   release creates).
2. Merging that pull request is the release. release-please creates the `vX.Y.Z` tag and a
   GitHub Release page, and the tag runs `release.yml`, which publishes the image as above.

The release pull request is a deliberate gate: changes collect on `main` until someone decides
to ship them. It is never auto-merged — the Dependabot auto-merge workflow acts only on pull
requests opened by `dependabot[bot]`.

release-please authenticates as the GitHub token broker's `release` App, not with
`GITHUB_TOKEN`. GitHub starts no workflows from anything done with `GITHUB_TOKEN`, so a
release created with it would produce a tag and no image, and report no error. The workflow
exchanges its OIDC token for an hour-long App token under
`.github/chainguard/release-please.sts.yaml`; the header of `release-please.yml` lists the
permissions it carries.

Do not push a `v*` tag by hand. It would still publish an image, but release-please would not
know about it, and its next release pull request would propose a version from the wrong
starting point. To force a particular version, put a `Release-As: 2.0.0` footer in a commit
instead.

### Commit messages decide the version

The version release-please proposes comes from [Conventional
Commits](https://www.conventionalcommits.org/en/v1.0.0/). This repo merges with merge
commits, and __the merge commit's subject is the pull request title__, so the title is what
release-please reliably reads. Give every pull request a title in the same form as its commits:

| Commit | Release | Example |
| ------ | ------- | ------- |
| `fix:` or `deps:` | PATCH | `fix: return 401 for a truncated signature` |
| `feat:` | MINOR | `feat: add an optional PUBSUB_ORDERING_KEY setting` |
| `!` after the type, or a `BREAKING CHANGE:` footer | MAJOR | `feat!: rename PUBSUB_TOPIC_NAME to TOPIC` |
| `perf:`, `revert:`, `build:` | PATCH | `build: strip debug symbols from the binary` |
| `docs:`, `chore:`, `ci:`, `test:`, `refactor:`, `style:` | none on their own | `ci: bump actions/checkout` |

"None on their own" means the commit is left out of the changelog and does not make a release
pull request appear; it still ships in the next release that something else triggers. The
mapping is `changelog-sections` in
[`release-please-config.json`](release-please-config.json): a type releases exactly when its
section is not hidden.

Dependabot's commits already follow this: Go module and base image bumps arrive as `deps`, so a
security fix becomes a patch release proposal without anyone rewording it, and Actions bumps
arrive as `ci`, which release nothing because they change neither the image nor the module.
The one Dependabot case to reword by hand is an upgrade that changes what the service does —
a MINOR under the list below — which `deps:` would release as a patch.

__Mislabelling a breaking change is the one mistake nothing catches.__ A `fix:` that is really
breaking releases as a patch, and a patch is exactly what consumers auto-merge, so it deploys
itself unreviewed. Decide the position from the list below, then choose the type to match.

__Why the title, and the repo setting it depends on.__ release-please walks `main` newest
first by commit date and stops at the last release's commit. A pull request's own commits keep
the dates they were made, so a branch opened before the last release (a Dependabot pull request,
typically) has commits that sort behind that stopping point and are never read. That is how
#106's golang bump merged after v1.0.1 and released nothing (#109). The merge commit is always
the newest commit, so it is always read, and it carries the change only because the repository
sets merge commit messages to the pull request title. Check that it still does:

```sh
gh api repos/pmgledhill102/gcp-discord-bot-go --jq '{merge_commit_title, merge_commit_message}'
# {"merge_commit_message": "BLANK", "merge_commit_title": "PR_TITLE"}
```

If that setting ever goes back to GitHub's default ("Merge pull request #N from …"), releases
depend on commit dates again and some changes silently release nothing. When a pull request's
own commits are newer than the last release, release-please reads them as well as the merge
commit, so the same change can appear twice in the changelog. That is cosmetic.

A commit whose subject is not a Conventional Commit is not an error to release-please: it is
silently left out of the version and the changelog. The `Commit messages` check
([`.github/workflows/commits.yml`](.github/workflows/commits.yml)) fails a pull request that
adds one, so it is reworded before it merges rather than quietly never released.

### What the version numbers promise

Semantic versioning here is load-bearing rather than decorative, because at least one consumer
auto-merges Dependabot bumps and holds the rest for a human. A breaking change released a
position too low does not get reviewed — it merges itself and deploys. Patch and minor bumps
land on their own; a major waits for a person:

- __MAJOR__ — anything that makes an existing deployment stop working when the image tag is
  swapped and nothing else changes. A new required environment variable, or a rename of one;
  a change to the endpoint path Discord is pointed at; a change to the response contract; a
  change to the container's port, user or entrypoint; a new IAM permission the service account
  needs.
- __MINOR__ — new behaviour that an existing deployment can ignore. A new optional environment
  variable with a backwards-compatible default, an additional handler, a dependency upgrade
  that changes what the service does without changing what it requires.
- __PATCH__ — bug fixes, security and dependency bumps with no observable change in behaviour,
  base image updates, build changes.

__Two artefacts, one version.__ This repo publishes a container image *and* a Go module, and
the tag covers both, so a change that breaks either one is breaking. For the image that means
the container's contract with its environment — required variables, endpoint path, port, user.
For the module it means the exported API and the import path. A release that changes nothing
for one of them still carries the other's number.

## More Information

[Discord Developers - Handling Interactivity](https://discord.com/developers/docs/getting-started#step-3-handling-interactivity)

[Cloud Run - Execution environments](https://cloud.google.com/run/docs/configuring/execution-environments)

[Cloud Run - Health checks](https://cloud.google.com/run/docs/configuring/healthchecks)

[Cloud Run - CPU allocation and billing](https://cloud.google.com/run/docs/configuring/services/cpu)
