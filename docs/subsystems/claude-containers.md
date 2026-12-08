# Claude accounts in containers (claudectr)

A saved Claude account can run its Claude Code in a container of its own
instead of on this machine: one long-running container per account, on a
Linux host with rootless docker. Its turns (`-p` and the interactive mode),
its warm-ups and model tests, and its `/usage` reads all run there. Sign-in
stays on the host; the account's config folder is mounted into the
container, and Claude Code inside keeps the sign-in fresh as it does on the
host. The user's own account (Claude Code's own `~/.claude`) never runs in a
container.

Phases 1 and 2 of the design are what this page describes: the runs in
containers, and the containers kept in step with the accounts
(Reconciling), each with its own room and memory, the runs' pids there,
sign-in in a one-off container when asked, and a SOCKS proxy's bridge on
the containers' network.

## Source of truth

- `claude-containers.json`, beside `settings.json` (`claudectr.Path`), never
  `settings.json` itself. `enabled` turns the feature on; an account runs in
  a container only when its own entry under `accounts` (by email) has
  `"enabled": true` too. `defaults` and each account's entry set `cpus`,
  `memoryMiB`, `pidsLimit`, `user`, `uid`, `gid`, `home`, `workDir`,
  `hostname`, `env` (TZ, LANG, SHELL…) and `idleStopMinutes`, field by
  field (`Spec.over`). Unset, the box is a plain developer's: user `dev`, uid
  1000, `/home/dev`, `/home/dev/work`, hostname `devbox`, 1 CPU, 1 GiB,
  512 pids, `SHELL=/bin/bash`, `LANG=en_US.UTF-8`, TZ the host's.
  `image`, `network`, `docker` (`cli`, `context`, `host`), `callback`
  (`auto` or `host:port`) and `signIn` (`container`, or unset for this
  machine) apply to all.
- A file that can't be read or parsed is an error for every saved
  account's run, never "off" (`claudectr.Load`).
- `magpie claude-ctr status|enable <email>|disable [<email>]|recreate
  <email>|image build|tools update [--magpie <file>]` edits and reads it
  (`internal/cli/claude_ctr_cli.go`).

## Runtime path

`claudeBinaryIn(configDir)` (`internal/gateway/claude_ctr.go`) is where a
run in a saved account's folder picks its Claude Code. With a container,
`ctrFor` builds the account's `claudectr.Target`, has it running and
answering (`Target.Ensure`) and its callback listener up, and the run's
`claudeCLI` carries it (`ctr`). Every `claudeCLI` method starts with that
branch. An error there is the run's: **a run never goes to this machine's
Claude Code instead** (the owner's call, 2026-12-07).

`Ensure` (`internal/claudectr/docker.go`), one at a time per container:

1. refuses anything but a Linux host (`HostOK`), a daemon that is Docker
   Desktop's on any host (`docker info` names Docker Desktop or
   linuxkit), and one reached over `tcp://` without TLS (see Security);
2. makes the network when missing (inter-container traffic off) and reads
   its gateway address;
3. inspects the container: none → `docker run` (`createArgs`); stopped →
   started, or made again when its `magpie.spec` label differs; running
   with another spec → kept, logged, until `magpie claude-ctr recreate`;
   containers restart unless stopped;
4. runs `claude-ctr-run --health <config> <run root> -- <claude>
   --version` inside: the folders must be writable by the container's
   user, and Claude Code must start. A pass is kept 60s, unless a run's
   docker exec failed as docker does (exit 125–127: the shim leaves
   `.recheck` in the run folder) or `recreate` ran, from any process.

On a Linux host the container's magpie is this magpie, copied into the
tools folder by its version the first time a run needs it
(`helperFor`), so an update doesn't stop every account's runs.

The container is made with no token and nothing of the account's: `--init`,
`--pull never`, `--user uid:gid`, `--cap-drop ALL`, `no-new-privileges`,
`--read-only`, tmpfs `/tmp`, `/run/runs` and the home folder (owned by the
user), CPU, memory and pid limits, `sleep infinity`.

### A run: the shim and the wrapper

`claudeCLI.command` / `tuiCommand` run `magpie claude-ctr-exec -- <cmd>
<args>` on the host. That shim (`internal/claudectr/shim_unix.go`) is the
run's `proc.Tree` root, and starts `docker exec -i --user U -e NAME…
<container> <magpie> claude-ctr-run --id … --lease … --cwd … -- <cmd>
<args>`. The wrapper (`wrapper_unix.go`) starts the command in a session
of its own and writes its pid in `/run/runs`.

- docker exec passes no signal, and a killed docker CLI leaves the run
  going inside (T-304 spike). A SIGTERM to the shim, which is all
  `proc.Tree` sends the root, is passed in by a second `docker exec …
  claude-ctr-run --signal TERM`, tried again every 200ms until it lands
  (it can come before the wrapper wrote its pid). The docker CLI stays in
  the shim's group, so the tree's SIGKILL takes it too.
- The shim touches a lease file every 2s. The wrapper judges it by its own
  clock (how long the mtime has gone unchanged; the mtime is the host's)
  and ends the session with SIGTERM after 15s, SIGKILL 3s on. A failed
  read is unknown; only two misses running count as gone.
- When the command exits, the wrapper SIGKILLs what it left in its session.
- A one-off whose context ends (its caller gone) is stopped with a SIGTERM
  to the shim (`cmd.Cancel`), as an abort is, not a SIGKILL of the shim
  alone.
- The lease is made new (`O_EXCL|O_NOFOLLOW`) and touched by its
  descriptor: the run folder is the container's to write, and a link put
  there would have the host touch whatever it names.

The interactive mode's helper runs in the container too
(`<magpie> claude-tui-helper <claude> …`), with its own pty.

### Environment and paths

Only an allow-list goes in (`claudectr.allowed`): `CLAUDE_*`, `DISABLE_*`,
`MAGPIE_CLAUDE_*`, `ANTHROPIC_BETAS`, `DO_NOT_TRACK`,
`ENABLE_CLAUDEAI_MCP_SERVERS`, `IS_SANDBOX` and the proxy variables. Each is
passed as `-e NAME`, its value in the docker CLI's own environment: no
value, the setup-token included, is ever on a command line (docker events
show an exec's whole argv). HOME, USER, PATH, LANG, TZ and SHELL are the
container's own; nothing else of the host's (TERM_PROGRAM, TMPDIR, SSH_*)
goes in, and an allowed variable whose value is a host path the
container hasn't (`CLAUDE_CODE_TMPDIR` set on the host) is left out. The
spec's own `env` is on `docker run`'s command line and in `docker
inspect`: a name that says secret (TOKEN, KEY, SECRET, PASSWORD, AUTH…) is
refused.

| Host | Container | |
| --- | --- | --- |
| the account's config folder | `<home>/.claude` | mounted rw |
| `<cache>/claude-ctr-runs/<account>` | `/var/tmp/run` | mounted rw; each run's folder (`tempRoot`) |
| `<cache>/claude-ctr-tools` | `/opt/<brand>` | mounted ro: `claude/<ver>/claude`, `bin/<magpie ver>/<brand>` |
| magpie's work folder (`claudeWorkDir`) | `workDir` | the container's own, not mounted |

None of the container's paths names the host or magpie: Claude Code sends
its config folder's path upstream in auto permission mode (spike 5f). The
shim rewrites every host path in a value or an argument (`CLAUDE_CONFIG_DIR`,
`--mcp-config`'s JSON, `--append-system-prompt-file`, the guard file) and
the run's folder; JSON is rewritten only in `--mcp-config`, magpie's
own (a caller's `--json-schema` is passed as it is). A caller's own folder is never used (`callerWork` is
""): the run works in `workDir`, told the caller's. Claude Code names a
session's project and keys a trusted folder by `workDir`, so
`claudeSessions`, `replaySession`'s cwd, `claudeTrustKeys` and `dropOneOff`
go through `claudeCLI.inCtr`.

### MCP callback and proxy

A run's MCP helper calls back on a listener of the containers' own
(`ctrCallback`), which serves `POST /_magpie/claude-mcp/{token}` alone and
only for a live run's token: no other route of the gateway is behind it.
On Linux it binds the containers' network gateway address, and the
container's `host.docker.internal` is that address (`--add-host`). A
gateway address that is none of this computer's (rootless docker, whose
networks are in RootlessKit's namespace; a remote daemon) is an error
that asks for `callback`. A `callback` of `host:port` binds there and is
reached at that address itself. An unspecified address (`0.0.0.0`) is
refused.

A proxy on the host's loopback is named `host.docker.internal` in the
container, and `NO_PROXY` gets `host.docker.internal`. A SOCKS proxy's
HTTP bridge (Claude Code takes http:// proxies only) listens on the
containers' network's gateway address on Linux (`netproxy.BridgeOn`,
`claudectr.Proxied`), where they reach this computer. That address is
reached by more than the containers (another docker network's, a
neighbour routing to it), and the SOCKS proxy behind it is often on this
computer, where a tunnel to 127.0.0.1 would reach magpie's gateway
without a key. So the bridge takes only CONNECT tunnels, to port 443, of
a host that is no loopback, private or link-local address nor
`localhost`/`*.internal`, asked with its own key (`http://u:<key>@…`, the
value passed by name only). A name is passed on for the proxy to resolve
(socks5h): one that resolves to this computer reaches its port 443 only.
With a gateway that is none of this computer's (rootless docker), a SOCKS
proxy is refused: set an http:// one.

### Room, memory and pids

A run in a container takes its place in its container's own room
(`claudeCLI.room`, `roomForCmd` in `internal/gateway/claude_ctr_room.go`),
never in this machine's `claudeRoom`: as many as its `memoryMiB` holds
(`runsFor`, 1 GiB 6). A full room lets go of its own runs only
(`claudeRoomT.holds`): one account's container full never lets go of
another account's run, nor of one on this machine, and this machine's
room full never lets go of a container's. The room a run took is found
again from its command's environment (the shim's spec), for a one-off
(`runClaudeTree`), an abort's `leave` and the list of runs.

The shim's tree on this machine is a docker CLI, so what a run holds is
read in its container: its session's processes' resident pages, summed by
the container's magpie from `/proc` (`claude-ctr-run --rss`,
`claudectr.RunRSS`, kept 5s). Not the cgroup's `memory.current`: that
counts the page cache (Claude Code's 285 MB binary, read once) and the
tmpfs folders, and every run at once, so it sat near the limit and every
run would be let go after its turn. A run is kept for its next turn below
half its container's `memoryMiB`, three quarters while it waits on tool
calls (`ctrRunBudget`); the cgroup's own limit takes the container's
memory as a whole.

The gateway names each run (`MAGPIE_CTR_RUN`, never passed in), and the
wrapper writes the run's pid in the container beside its lease
(`.pid-<id>`). `/v1/magpie/claude-runs` gives a run's `container` and
`ctrPid` (read with `O_NOFOLLOW`, a number only), and `magpie claude-code
runs` says them.

### Reconciling

`keepCtrsReconciled` runs `claudectr.Reconcile` as the gateway starts and
every 10 minutes. A machine that never had `claude-containers.json` asks
docker nothing, and a file that can't be read changes nothing. For each
container named `<brand>-claude-<key>`:

- its account removed or handed over to Claude Code itself (no folder in
  `claude-accounts`), or no longer turned on: removed;
- made from other settings (`magpie.spec`): removed, and made again at
  once when it was running;
- idle past its `idleStopMinutes` (since a run last asked for it, or was
  in it at a look, or since magpie started; `-1` on an account turns the
  defaults' off): stopped; the next run starts it;
- idle otherwise: what runs left in its `/tmp` (a tmpfs, the container's
  memory) unchanged for an hour is removed (`claude-ctr-run --sweep`).

Each container is looked at under its `Ensure` lock, so a run asking for
it meanwhile waits and finds it made again or gone. A container with a
run in it (its room not empty, a run that asked for it in the last
minute, or a lease touched in the last 30s: a run of another process) is
left for the next look; a lease doesn't keep the container of an account
removed or turned off, since its run folder is the container's to write.
A sign-in's container left over an hour (`<brand>-claude-signin-<unix
time>-…`) is removed. The tools past the two newest Claude Codes and
magpies go, never this magpie's version, and copies left half-made.

### Sign-in in a container

With `"signIn": "container"`, a new account's `claude auth login`, and the
`auth status` after it, run in a one-off container (`claudectr.NewSignIn`,
the `claude-ctr-login` shim, `internal/provider/claude_signin_ctr.go`):
`docker run --rm -i`, made as an account's container is from `defaults`,
the same image and network, the sign-in's folder mounted as its config
folder, the tools read-only, variables by name only. Nothing there opens
the page, so Claude Code prints it and the page shows a code to paste,
which goes in as the run's input. A sign-in canceled sends the shim
SIGTERM, which removes the container. A container that can't be had, or
a file that can't be read, is the sign-in's error, never a sign-in on this
machine. Unset, sign-ins stay on this machine (the owner's first version).

## Tools and image

`magpie claude-ctr tools update` downloads the newest Claude Code for
Linux (`claudecode.LatestFor`, `InstallTo`; checked against Anthropic's
manifest) and copies this magpie, or `--magpie <Linux build>` on another
system, by its version; two versions of each are kept. A run uses the
newest Claude Code and the magpie of the host's own version.

`magpie claude-ctr image build` builds `<brand>-claude-base:<Dockerfile
hash>` from `internal/claudectr/Dockerfile` (Debian trixie-slim pinned by
digest; bash, ca-certificates, git, locales, tzdata; the default user).

## Security

- The docker socket is the host's root, unless rootless (the owner's
  platform). The containers' settings come from the user's own file.
- Docker Desktop is refused (`HostOK`): it hands a container's connection
  to `host.docker.internal` to the host as from 127.0.0.1, so a container
  reaches the gateway without a key (spike 3). A Mac needs an internal
  network and a sidecar first (T-312).
- Each container mounts only its own account's folder and run folder; the
  network keeps containers from talking to each other.
- `image` and `network` are checked as docker names, never a flag; the
  `host`, `none`, `bridge` and `default` networks are refused.
- Labels (`magpie.claude.account`, `magpie.spec`) stay on the host.

## Known limits (Phase 1)

- Rootless docker maps the container's uid 0 to the host user and other
  uids to subordinate ids, which can't write the account's folder (0700).
  The health check says so; set `"uid": 0` there (Claude Code then runs as
  root with `IS_SANDBOX=1`), or grant the subordinate uid by ACL. Checked
  on a real host in H-012.
- A proxy listening on the host's 127.0.0.1 only is not reachable from a
  Linux container; give one that listens on the gateway address.
- The host still reads the account's folder as written in it (the sign-in
  file, `.claude.json`, the sessions): a link the container put there is
  followed. Claude Code in the container has no tools of its own, so this
  needs code run in it first; hardening those readers is a follow-up.
- Rootless docker's callback: the default `auto` refuses (see above)
  until H-012 finds the address a rootless container reaches the host by;
  a SOCKS proxy's bridge there likewise.
- A container's room is sized by its memory alone; `claudeRunsMost`
  bounds this machine's runs only. Each run in a container still has its
  shim and a docker CLI on this machine, outside any room.
- An http:// proxy the user runs on this computer's loopback and every
  address (allow-LAN) is named `host.docker.internal` to the containers,
  which could ask it for this computer's loopback (Phase 1).
- That Claude Code passes a proxy's `user:key` from its address is
  checked on a real host in H-012.

## Verification

```
go test ./internal/claudectr ./internal/gateway -run 'Ctr|Shim|Wrapper|Ensure|Config|Create|Rewrite|Health'
go test ./internal/provider ./internal/netproxy -run Ctr
GOCACHE=$(go env GOCACHE) DOCKER_HOST=$(docker context inspect -f '{{.Endpoints.docker.Host}}') \
  go test -tags ctrreal -run CtrReal ./internal/claudectr
```

The unit tests use a fake docker on PATH that runs the wrapper (and a
sign-in's Claude Code) on this machine, with only the `-e` names' values; `TestCtrHooksPresent` fails when
a hook line in the bridge's files is gone. The `ctrreal` tests make a real
container (debian:trixie-slim, a stand-in Claude Code) and check the
environment, the work folder, the uid, a SIGTERM's end and a lease's.
