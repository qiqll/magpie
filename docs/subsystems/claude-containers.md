# Claude accounts in containers (claudectr)

A saved Claude account can run its Claude Code in a container of its own
instead of on this machine: one long-running container per account, on a
Linux host with rootless docker. Its turns (`-p` and the interactive mode),
its warm-ups and model tests, its `/usage` reads and its sign-in all run in
a container: the account's own for its runs, a one-off one for its sign-in
(see Sign-in in a container, below). The account's config folder is
mounted into the container, and Claude Code inside keeps the sign-in fresh
as it does on the host. The user's own account (Claude Code's own
`~/.claude`) never runs in a container. So while the containers are on, a
Claude sign-in here is never made Claude Code's own: the account is saved
as magpie's own, and its entry in the file is turned on with it (see
Signing in an account, below).

Phases 1 to 3 of the design are what this page describes: the runs in
containers, and the containers kept in step with the accounts
(Reconciling), each with its own room and memory, the runs' pids there,
sign-in in a one-off container; and (Phase 3) docker reached
through magpie's guard alone, each account on a network of its own whose
only way out is magpie's proxy, magpie itself in a container checked, and
the containers' state in the window.

## Source of truth

- `claude-containers.json`, beside `settings.json` (`claudectr.Path`), never
  `settings.json` itself. `enabled` turns the feature on; an account runs in
  a container only when its own entry under `accounts` (by email) has
  `"enabled": true` too. `defaults` and each account's entry set `cpus`,
  `memoryMiB`, `pidsLimit`, `user`, `uid`, `gid`, `home`, `workDir`,
  `hostname`, `env` (TZ, LANG, SHELL…) and `idleStopMinutes`, field by
  field (`Spec.over`). Unset, the box is a plain developer's: user `dev`, uid
  1000, `/home/dev`, `/home/dev/work`, hostname `devbox`, 1 CPU, 1 GiB,
  512 pids, `SHELL=/bin/bash`, `LANG=en_US.UTF-8`, TZ the host's. On
  rootless docker an unset `uid` or `gid` is 0 instead (see Rootless
  docker).
  `image`, `network`, `docker` (`cli`, `context`, `host`), `callback`
  (`auto` or `host:port`) and `signIn` (`container`; unset is the same while
  `enabled` is on a host that runs the containers, where any other value is
  refused) apply to all.
- A file that can't be read or parsed is an error for every saved
  account's run, never "off" (`claudectr.Load`).
- `magpie claude-ctr status|enable <account>|disable [<account>]|recreate
  <account>|image build|tools update [--magpie <file>]` edits and reads it
  (`internal/cli/claude_ctr_cli.go`). An account is named by its whole
  name, a Team or Enterprise seat's `me@x.com · Acme` included, or by the
  name magpie saved its Claude sign-in under: a setup-token account's
  `Claude setup-token …` is no email, and is found as any other
  (`ClaudeAccountsSaved`). The name whole comes first, in the file
  (`Config.ExactEntry`) and among the saved accounts: `me@x.com` is the
  account of its own beside a seat `me@x.com · Acme`. Only a bare email
  goes on to the seats, from the file and the saved accounts together; one
  seat is the account the email names, several are an error, as a word
  naming no account is, and neither writes the file. A new account's entry
  is made under the name the word resolved to. Every change of
  the file is `claudectr.Update`: a read, a change and a write under a lock
  beside it, so a sign-in turning an account's container on and a
  `magpie claude-ctr` in another window don't lose each other's change.
  The window shows it and sets
  nothing (see The window).

## Runtime path

`claudeBinaryIn(configDir)` (`internal/gateway/claude_ctr.go`) is where a
run in a saved account's folder picks its Claude Code. With a container,
`ctrFor` builds the account's `claudectr.Target`, has it running and
answering (`Target.Ensure`) and its callback listener up, and the run's
`claudeCLI` carries it (`ctr`). Every `claudeCLI` method starts with that
branch. An error there is the run's: **a run never goes to this machine's
Claude Code instead** (the owner's call, 2026-12-07).

The same holds for the `claude auth status --json` a lapse's log asks
(T-371, `logClaudeLapseFacts`): for a saved account whose folder runs in
a container (`claudeDirRunsInCtr`: the file alone, whatever the host, as
`ctrFor` reads it), provider asks it through `ClaudeAuthStatusInCtrVia`,
which the gateway sets to `ctrAuthStatus`: the container's Claude Code,
through the shim, in the account's run folder, through the account's
proxy and the region hold. Claude Code is given 5s once the container is
up and the ask has its room there; the log's wait for the whole, the
container's making included, ends at 2 minutes. A container not up
(on a host that runs none too), docker's own exit (125-127), a
`claude-containers.json` that can't be read, or no gateway here to run
the containers, logs `unknown` with why; the host's Claude Code is asked
only for an account with no container
(`TestClaudeLapseAuthStatusContainerNotUp`,
`TestClaudeLapseAuthStatusContainerOnAnyHost`,
`TestCtrAuthStatusAtLapseNeverOnThisMachine`).

`Ensure` (`internal/claudectr/docker.go`), one at a time per container:

1. refuses anything but a Linux host (`HostOK`), a daemon that is Docker
   Desktop's on any host (`docker info` names Docker Desktop or
   linuxkit), and one reached over `tcp://` without TLS (see Security);
   with magpie itself in a container, one whose folders docker's host
   doesn't see at the same paths (see magpie in a container);
2. makes the account's own network when missing (`<network>-<key>`,
   `--internal`, inter-container traffic off), refuses one of that name
   that isn't internal, reads its gateway address and bridge, and has
   its fence up (see The fence); a fence that can't go up is the run's
   error, and no container is made;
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

### The account's folder: written in the container, read inside it

The account's config folder is the container's to write, and a link
Claude Code (or a tool of its) put there would have this machine read or
write whatever it names (T-386). So:

- What magpie writes there, the container writes: each interactive run's
  start (`trustWork`, `trustCaller`) has the container mark onboarding
  done and the run's folder trusted in its `.claude.json`
  (`Target.MarkConfig`, a `docker exec` of `claude-ctr-run --mark`, one at
  a time per container: `ctrMarkFor`), and a one-off's session is removed
  there (`Target.DropSession`, `claude-ctr-run --drop-session`,
  `ctrDropFor`). The wrapper reads `.claude.json` never through a link
  and replaces it by a rename; a file that doesn't parse is left as it
  is. This machine writes neither (`claudeOnboarded` and
  `ClaudeTrustFolder` leave an account `claudeDirInCtr` names, and an
  unreadable `claude-containers.json`; `ErrClaudeDirInCtr`). An account
  that runs here is marked on the host as before.
- Every other removal of a session in a saved account's folder
  (`removeSession`: ended runs, a cut, the sweep) is made inside that
  folder (`removeSessionIn`, `os.Root`), and so are the bridge's session
  copies, cuts and transcripts (`sessionRead`, `sessionStat`,
  `sessionWrite`) and the sign-in `claudeSavedDir` puts there, with the
  host's marks for an account that runs here
  (`provider.WriteClaudeAccountFile`: a file of its own renamed over the
  name): a link in place of `projects`, a project or a file leads nowhere
  outside it, and a session that is a link is not copied.
- What magpie reads there (the sign-in, the profile's plan, the models
  and catalog, the marks before writing them) is read inside the
  account's folder and never through a link of the file's own name
  (`readClaudeState`, `openClaudeSaved`), for every saved account, in a
  container or not. Such a read is unknown: the last good read is kept
  (`readSavedKeepingGood`), and a sign-in unread leaves the saved login
  as it is (`syncClaudeDir`).

`TestClaudeDirSignInThroughALinkNotRead`,
`TestClaudeDirProfileThroughALinkNotRead`,
`TestClaudeMarksNeverThroughALink`, `TestClaudeMarksLeaveAContainerAccount`,
`TestClaudeAccountFileWrittenNeverThroughALink` (provider); `TestWrapperMarksTheConfig`, `TestWrapperMarkLeavesALink`,
`TestWrapperDropsASession`, `TestTargetMarksInTheContainer` (claudectr);
`TestCtrMarksAskedOfTheContainer`,
`TestRemoveSessionStaysInTheAccountsFolder`,
`TestCopySessionNeverThroughALink` (gateway).

### The guard in front of docker

No docker CLI magpie runs for the containers reaches the daemon itself
(`internal/claudectr/guard.go`). Each process that runs one (the gateway,
the CLI, the shims when not given the gateway's) listens on a socket of
its own, in a folder only its user reads (under `XDG_RUNTIME_DIR` where
there is one, made again when a cleaner took it), and the CLI is pointed
at it (`DOCKER_HOST`; `DOCKER_CONTEXT` and the TLS variables dropped). The
file's `docker.cli` must be a `docker` (another program needn't take
`DOCKER_HOST`). Which
daemon it is in front of comes from the file's `docker` (`host`,
`context`), `DOCKER_HOST`, the current context in the CLI's config, or
`/var/run/docker.sock`; only a unix socket is guarded, so a daemon over
TCP or SSH is refused. The shims are given the gateway's guard
(`Docker.Via`, in their spec); the file can't name one (`Load` drops it).
`magpie claude-ctr image build` alone goes straight to docker: it is the
user's own build.

What it lets through, everything else answered 403 with why. A path is
judged as it is sent (one not plain, or encoded, is refused), at API
1.40 or newer (below 1.24 the daemon takes a HostConfig on a start), and
no request but a create or an exec carries settings in its body:

- ping, version, info; a list of containers filtered by the accounts'
  name prefix, with no pattern character (docker reads it as one);
- a container made (`POST /containers/create`) only by a guard given the
  image and the networks (an account's Target, a sign-in's): named
  `<brand>-claude-<key>` and labelled `magpie.claude.account=<key>` (or
  `-signin-<time>-<hex>` and `magpie.claude.signin=1`; a key is 16 hex
  digits), from that image alone, on
  `<network>-<key>` (`<network>-signin`) alone, every capability dropped,
  no security option but no-new-privileges, extra hosts only
  `host.docker.internal`, and mounts only the account's config folder and
  run folder (a sign-in's `claude-accounts/signin-*` folder) and the tools
  read-only, and logs kept on this computer (`json-file`, `local`,
  `none`; the others are sent from the host's network, around the
  container's). Any other HostConfig field set is refused: privileged, the
  host's network, pid, ipc, uts or user namespace, an added capability or
  device, a published port, `--mount`, another container's volumes, a
  cgroup parent, sysctls, and MaskedPaths or ReadonlyPaths emptied
  (`systempaths=unconfined`); an empty list counts as unset only where it
  means none;
- inspect, start, stop, kill, wait, attach, resize, exec and remove of a
  container that is an account's or a sign-in's (looked up on the daemon:
  name and label both), an exec not privileged, and an exec's start,
  resize and inspect when its container is one; magpie's own container's
  inspect (see magpie in a container);
- a network made, read or removed when it is one of the containers'
  (`<network>-<16 hex>` or `<network>-signin`); made only internal, a
  plain bridge with no option but enable_icc, its addresses docker's own
  to choose;
- the image's own inspect.

An attach or an exec's start is joined after the daemon's 101, each way
closed on its own (a run's input ends before its output).

The daemon's socket is still the host's root (unless rootless), and any
process of the user's reaches it directly: the guard bounds what magpie's
own code, and what a setting gets onto a docker command line, can do with
it.

### MCP callback and proxy

A run's MCP helper calls back on a listener of the containers' own
(`ctrCallback`), which serves `POST /_magpie/claude-mcp/{token}` alone and
only for a live run's token: no other route of the gateway is behind it.
On Linux it binds the containers' network gateway address, and the
container's `host.docker.internal` is that address (`--add-host`). On
rootless docker that address is in RootlessKit's namespace, where the
listener is made (see Rootless docker). A gateway address that is none of
this computer's otherwise (a remote daemon) is an error that asks for
`callback`. A `callback` of `host:port` binds there, on this computer's
own network, and is reached at that address itself. An unspecified
address (`0.0.0.0`) is refused.

Each account's network is internal: its container reaches nothing but
this computer at the gateway address. Its runs' only way out is magpie's
proxy there (`netproxy.BridgeOn`, `claudectr.Proxied`), which every run is
given as `HTTPS_PROXY`, `HTTP_PROXY` and `ALL_PROXY`, with `NO_PROXY`
`host.docker.internal`; the run's own proxy variables are dropped. It
carries through the proxy for Claude (an http://, https:// or SOCKS5 one,
the user's loopback one included, as this computer reaches it), or
straight out with none. That address is reached by more than the
containers (another docker network's, a neighbour routing to it), and a
tunnel to 127.0.0.1 would reach magpie's gateway without a key. So it
takes only CONNECT tunnels, to port 443, of a public address
(`netguard.Public`: no loopback, private, link-local, CGNAT or
198.18.0.0/15 one) or a name that isn't `localhost`/`*.internal`, a
single label or an address spelled as a number, asked with its own key
(`http://u:<key>@…`, the value passed by name only).
Through a proxy a name is passed on for it to resolve; straight out, a
name is dialled at the addresses it resolves to only when every one is
public (`dialPublic`). It listens on the gateway address when that is
this computer's, or in RootlessKit's namespace with `callback` auto, else
on the address `callback` names; with none every run is refused.

### The fence

An internal network stops what a container sends past this computer,
not what it sends to it: every service here listening on every address
(sshd, a proxy with allow-LAN, another magpie) answered at the gateway
address (ECS, 2026-12-08: 22 and another magpie's 3430 were reached). So
each account's network, and the sign-ins', is fenced (`fence.go`): a
chain `CLAUDECTR-<bridge>` in the filter table, which INPUT's *first*
rule (`-i <bridge>`) jumps to, holds one `RETURN` per listener magpie made
for the network (`-d <address>/32 -p tcp --dport <port>`) and ends in a
DROP; ip6tables gets the same chain, with no listener (nothing is served
on IPv6; a callback the file names on an IPv6 address is added there).
FORWARD's first rule drops what comes from the bridge, so a NAT rule
elsewhere can't route it to a service this computer forwards to. A
RETURN goes on to INPUT's other rules, so the user's own firewall still
has its say on what is let through.

- `hostAddr` has it up (`fenceNet`) before the container is made, and
  every run's `Ensure` and every Reconcile look mend it: a DROP or jump
  another program removed, and a jump another program pushed off the
  first rule (a "docker with ufw" ACCEPT, an ESTABLISHED jump), are put
  back, and a chain this magpie hasn't rebuilt since it started is
  rebuilt. That rebuild is the one thing that drops another magpie's
  listeners on the same network: its next run puts them back.
- The callback listener (`Target.OpenCallback`, after `ctrCallbackIn`)
  and magpie's proxy (`claudectr.OpenProxy`, the run's env's
  `HTTPS_PROXY`) are let through as they are made, for each run
  (`OpenFence`); a network with no fence up lets nothing through, so a
  listener is never served to a network that reaches more.
- The DROP goes in before the rules it replaces are taken out, and the
  jump only once the chain ends in it, so the fence is never open on the
  way (`TestFenceMendedAndRebuiltClosed`).
- On rootless docker the bridge is in RootlessKit's namespace, where
  services this user starts there (rootlesskit's port driver, a
  `--net=host` container) listen too: the rules are made there, by
  magpie's helper (`magpie claude-ctr-fence <namespace> <op>`) under
  `nsenter -U --preserve-credentials -m -n -t <pid>`, which checks it is in
  the namespace found; `-m` so iptables takes the lock dockerd there
  takes. RootlessKit's user namespace is root there, so no privilege of
  this computer's is needed.
- Rootful, magpie changes this computer's firewall: it runs as root, or
  with `CAP_NET_ADMIN` and `CAP_NET_RAW` (systemd's
  `AmbientCapabilities=`; iptables-legacy's `/run/xtables.lock` is root's
  alone, so -legacy needs root). Without, with no iptables (iptables-nft
  or -legacy, looked for in `/usr/sbin`, `/sbin`, `/usr/bin`, `/bin` only,
  never PATH), with no ip6tables on a network with IPv6 (a bridge with no
  IPv6 address needs none), or with the bridge in no namespace here (a
  remote daemon, magpie in a container of its own network), the run is
  refused, never one whose network reaches more. The helper refuses a name
  that is no bridge, asked over netlink (RTM_GETLINK's IFLA_INFO_KIND),
  not from `/sys/class/net/<name>/bridge`: sysfs answers for the network
  namespace its mount belongs to, and in RootlessKit's namespace (below)
  `/sys` is the host's, where no rootless network's bridge is. So magpie's
  own binary isn't a way to drop a physical interface's traffic.
- Reconcile's look ends with a sweep (`sweepFences`): every
  `CLAUDECTR-` chain whose bridge is gone (a network the same look
  removed, an account turned off by `disable` among them, or one removed
  by hand) is taken out, jump and chain. A container whose network can't
  be fenced is stopped, and logged, so one that reaches more runs nothing.

### Rootless docker

A rootless daemon (`docker info`'s security options name `rootless`) runs
in RootlessKit's own user and network namespaces, with every network it
makes: an account's internal network reaches its gateway address there,
none of this computer's. `hostAddr` (`internal/claudectr/docker.go`) then
finds that namespace by the pid dockerd-rootless.sh keeps beside the
daemon's socket (`<socket's folder>/dockerd-rootless/child_pid`; the socket
is the guard's upstream, the file's `docker` host or context included:
`daemonSocket`), taken only when the process is this user's and in a
namespace other than magpie's (`rootlessNS`, `nsOf`). Rootless is read
from `docker info`'s security options as a list (`rootlessSaid`). Not found, the
run is refused, never one whose callback and proxy no container reaches.

- The callback listener and magpie's proxy are made in that namespace, on
  the gateway address, port 0 (`NetNS.Listen`): magpie's helper (`magpie
  claude-ctr-listen <address> <namespace>`) is started under the system's
  `nsenter -U --preserve-credentials -n -t <pid>` (`/usr/bin`, `/bin`
  before PATH), checks it is in the namespace found (the pid may be
  another process's by then), makes the listener and hands it back over a
  socket pair (SCM_RIGHTS); the gateway checks its address and serves it.
  It is made with the listeners' locks let go, a helper taking seconds. A
  socket stays in the namespace it was made in, so nothing listens on
  this computer's addresses for the containers, the networks stay
  internal and the proxy (`netproxy.BridgeIn`) is still their one way
  out; its tunnels are dialled from this computer. A listener is kept by
  namespace (its `/proc` link), so a daemon restarted, in a new
  namespace, gets new ones.
- The daemon maps the container's uid 0 to this user and every other uid
  to a subordinate id, which can't write the account's folder (0700, this
  user's) and whose files there this user couldn't read back. An unset
  `uid` or `gid` is 0 then (`Spec.rootless`), so Claude Code runs as root
  in the container (`IS_SANDBOX=1`, `asRoot`), which is this user, with
  every capability dropped; `user`, `HOME` and the box's other settings
  stay as set. A `uid` or `gid` the file sets is kept, and the health
  check says when it can't write. A `callback` the file names is bound
  on this computer's own network, as it says.
- That is a trade: a container escape (a runc bug) under uid 0 is this
  user, who can read every account's sign-in, where a subordinate id
  could read nothing of the user's; it is what a rootful daemon's uid
  1000 usually is too. Keeping the subordinate id with an ACL on the
  account's folder doesn't work: Claude Code writes its sign-in 0600,
  and the ACL mask then shuts out every named user, this one included.
  An idmapped mount, once docker gives one, would keep both.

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
docker nothing, and a file that can't be read changes nothing. A
removed account's directory (`forgetClaudeDir`: the account removed,
handed over to Claude Code itself, or signed in afresh) asks
`claudectr.RemoveAccount` for its container and network at once, after
`loginsMu` is let go and on a goroutine of its own (docker is never asked
under a lock a sign-in or the page's poll waits on); it asks for a folder
that existed, and leaves the entry in the file as the user set it. A
removal that fails is left to the next look here. For each container
named `<brand>-claude-<key>`:

- its account removed or handed over to Claude Code itself (no folder in
  `claude-accounts`), or no longer turned on: removed, and its network;
- made from other settings (`magpie.spec`): removed, and made again at
  once when it was running;
- idle past its `idleStopMinutes` (since a run last asked for it, or was
  in it at a look, or since magpie started; `-1` on an account turns the
  defaults' off): stopped; the next run starts it;
- its account can serve no run — its sign-in lapsed (it has to be made
  again), or the user marked it banned or disabled, or it rests after
  Anthropic answered `authentication_failed` (`provider.ClaudeCtrAccountDead`
  reads `logins.json` as kept: an account not saved, or a file never read
  yet, is not dead, and a read that fails after a good one keeps the
  accounts read before): stopped, not removed, ahead of a remake for other
  settings; its folder and the user's entry (`idleStopMinutes` included)
  stay, and once the account can serve again its next run starts it;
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

### magpie in a container

magpie itself in a container, given its host's docker socket (docker out
of docker), names the folders it mounts by its own paths, which the
daemon reads as its host's. `doodOK` (`internal/claudectr/dood.go`) finds
magpie's container (`.dockerenv` or `/run/.containerenv`; its id from
`/proc/self/mountinfo`, else `/proc/self/cgroup`), reads its mounts
through the guard, and needs each of `claude-accounts`,
`claude-ctr-runs` and `claude-ctr-tools` in a bind mount whose source is
its destination (`-v P:P`). Until then `Ensure` and a sign-in refuse,
saying which to mount; so does `magpie claude-ctr enable`, and `status`
and the window say why. A container whose id isn't found, or that this
daemon doesn't know (another docker's), is refused too. Its callback and
proxy also need the containers' gateway to be one of its addresses
(`--network host`), or `callback`.

### Sign-in in a container

A new account's `claude auth login`, and the `auth status` after it, run in
a one-off container (`claudectr.NewSignIn`, the `claude-ctr-login` shim,
`internal/provider/claude_signin_ctr.go`): `docker run --rm -i`, made as an
account's container is from `defaults` (and the settings the page names,
below), the same image, on the sign-ins' own
internal network (`<network>-signin`) with magpie's proxy its way out, the
sign-in's folder mounted as its config folder, the tools read-only,
variables by name only. Nothing there opens the page, so Claude Code
prints it and the page shows a code to paste, which goes in as the run's
input. A sign-in canceled sends the shim SIGTERM, which removes the
container. `signIn` says so, and so does leaving it unset while the feature
is on: a sign-in on this machine with the containers on is what the
standard leaves out (T-385). Only a host that runs no container (not Linux)
takes a `signIn` other than `container` as this machine's Claude Code,
where none can run one; on a Linux host a value that is neither `container`
nor unset is refused. A container that can't be had, or a file that can't
be read, is the sign-in's error, never a sign-in on this machine.

The sign-in's container is the account's in the settings the page names
for it: its time zone and language (TZ, LANG), shown from `defaults` and
sent with the sign-in (`SignInOptions.CtrEnv` / `ctrEnv`), are the
container's (`NewSignIn`'s `over`), and on a sign-in done they are written
into the account's `accounts.<email>` entry (`claudeCtrTake`: a new entry
is made with them; one already there keeps its other fields and takes
these envs). The image is named with the sign-in's locales too
(`Config.localesWith`), so a language the file doesn't name yet is asked
to be built (`magpie claude-ctr image build`) rather than run in C. Signed
in to again, an account the file names (`SignInOptions.User`) has its
entry's settings in its sign-in container, as its own container will. The
window's sign-in sheet shows the two fields where `/api/claude/mode` says
`signInCtr` (a Linux host that signs in in a container), with `ctrTZ` and
`ctrLang` its defaults (`SignInDefaults`).

### Signing in an account

A Claude account signed in here while the containers run on this host and
the file turns them on is magpie's own account, never Claude Code's own
sign-in in `~/.claude` (`claudeCtrRuns`, `internal/provider/claude_ctr_own.go`;
the sign-in's `using` in `addLoginWith`, `internal/provider/signin.go`),
and its entry in the file is turned on with it (`claudeCtrTake`, as
`magpie claude-ctr enable` sets it), so its first run is in its container.
Were it Claude Code's own, it would run on this machine and in no
container (`AgentsOwn`), so the first account signed in in container mode
was the one account the containers never covered. An account the file
already names keeps its entry, on or off: that is the user's own setting.
The sign-in logs where the account lands in app.log (`logClaudeSignIn`,
`internal/provider/claude_runlog.go`: `claude: sign-in account=… where=container:<container name>|host|unknown`),
and each run line the gateway writes names the account's container
(`where=container:<name>`, see [Claude subscription bridge](claude-subscription-bridge.md#what-applog-says-of-a-claude-code-run-t-388)).

The entry is written before the account is saved, and failing to write it
makes the sign-in fail with nothing saved: a file that can't be read is an
error then (it counts as on, since every saved account's run is refused on
such a file rather than started on this machine), and so is one that can't
be written. The alternative, an account saved and run on this machine with
the file's error only in the log, is what the sign-in refuses. It checks
this host and the file, not the daemon: on a host whose docker isn't
answering, the account's runs fail until it is back (`magpie claude-ctr
enable` asks `HostReady` before turning an account on; a sign-in can't
wait on it under the sign-in's lock).

With the containers off, or on another system (`HostOK`), the first
account signed in is Claude Code's own as before, and the file is not
touched. An account signed in before the containers were on stays where it
was: the first one is Claude Code's own, left in `~/.claude` as it is, and
the others are magpie's own, run on this machine until the file turns
their containers on.

Claude Code itself is not signed in to an account whose runs are in its
container here: signed in to it, its runs would go on this machine
instead, in no container. The switch, `magpie accounts use`, "keep signed
in to this account" and "make first" refuse it, naming `magpie claude-ctr
disable` (`errClaudeCtrSwitch`, `claudeCtrFor`; the guards in
`switchSavedLogin`, `SetKeepLoginAs` and `arrangeLoginsAs`); magpie's own
switch to a spare and `magpie accounts switch … next` pass such an account
by (`NextLogin`, `NextInOrder`), as do `signInToFirst` and a kept account.
A file that can't be read refuses it too: where the runs go is unknown,
never off (`errClaudeCtrUnknown`).

An account Claude Code was signed in to before the containers were on
stays in `~/.claude`, and its entry in the file — turned on then, or by
hand — runs nothing anywhere (the owner's decision of 2026-12-16: no
account is moved, the runs stay where they are). `magpie claude-ctr
status` says so of it, "Claude Code itself is signed in to it: runs on
this machine", rather than naming a container that is never made, and
`magpie claude-ctr enable` refuses it, naming the two steps: sign Claude
Code out of it, then sign the account in again with the containers on
(`signIn` container, its sign-in in a one-off container), which is magpie's
own (`ClaudeCodeOwn`, `ClaudeAccountHere`, `errClaudeCtrOwn`; T-383). A
`logout` keeps magpie's record of the
account (lapsed), so its entry is not called gone; an account magpie has
removed (`magpie accounts remove`, or handed to Claude Code and gone) is
said to be no such account any more, and `magpie claude-ctr disable` on
it takes the entry away; the entry stays after the account is removed,
as the user set it (its container is removed at once, `RemoveAccount`).
What can't be read is unknown, never none: logins.json unread
leaves a missing account possibly only one that couldn't be read
(`LoginsKnown`), Claude Code's own sign-in unread — a keychain item turned
down, a sign-in that names no account — leaves whether the account is the
one in `~/.claude` unknown (`ClaudeCodeSignedInUnknown`), and then status
says neither, and `enable` refuses rather than making an entry on a guess
(`errClaudeCtrOwnUnknown`).

`TestClaudeFirstSignInWithContainersOnIsMagpiesOwn`,
`TestClaudeFirstSignInWithContainersOffIsClaudeCodesOwn`,
`TestClaudeSignInKeepsTheContainersOwnSetting`,
`TestClaudeSwitchToAContainerAccountIsRefused`,
`TestClaudeCtrTakeWritesNothingOnAFileThatCantBeRead`,
`TestClaudeAccountHereSaysOwnSavedOrGone`,
`TestClaudeAccountHereUnreadIsUnknown` and `TestClaudeCodeOwnNamesASeatWhole`
(`internal/provider/claude_ctr_own_test.go`) exercise these, and
`TestClaudeCtrStatusSaysClaudeCodeOwnRunsHere`,
`TestClaudeCtrEnableRefusesClaudeCodesOwn`,
`TestClaudeCtrStatusSaysAnEntrysAccountIsGone` and
`TestClaudeCtrEnableRefusesAClaudeSignInItCantRead`
(`internal/cli/claude_ctr_cli_test.go`) the CLI's.

## The window

The Claude Code provider's editor has an "Accounts in containers" row
under "Claude Code runs as" (`claudemode.js`), only when
`/api/claude/mode` says the file turns the containers on (`ctr`, also
when it can't be read). `GET /api/claude/containers`
(`internal/gui/claude_ctr.go`, `claudectr.StatusOf`; the CLI's `magpie
claude-ctr status`) lists each account in the file with its container's
state (Running, Not made yet, Stopped, docker's own word otherwise, or
On this machine), the container's name on hover, why its runs fail, and
why none runs from this magpie at all. Nothing there sets anything (the
owner's call, 2026-12-07). It reads the file alone, so the two entries
above — Claude Code's own sign-in and an account gone — are still a
container not made yet there, until it reads the accounts too (T-383's
window half).

## Tools and image

`magpie claude-ctr tools update` downloads the newest Claude Code for
Linux (`claudecode.LatestFor`, `InstallTo`; checked against Anthropic's
manifest) and copies this magpie, or `--magpie <Linux build>` on another
system, by its version; two versions of each are kept. A run uses the
newest Claude Code and the magpie of the host's own version. Claude Code
is held at `claudecode.Highest` (2.1.337, T-344), the last that loads
the helper's tap, which is how a container account's 5-hour and 7-day
windows are read from its replies: `LatestFor` names Highest's build past
it, and `newestClaude` and `keepNewest` rank a build over Highest below
every other (`claudecode.Better`), so one `tools update` steps a tools
folder over it back. Until then the reconcile loop logs, once a version,
that the containers run one over Highest and what steps them back
(`sayOverHighest`).

`magpie claude-ctr image build` builds `<brand>-claude-base:<hash>` from
`internal/claudectr/Dockerfile` (Debian trixie-slim pinned by digest; bash,
ca-certificates, git, locales, tzdata; the default user). It makes the
locales the file's containers name (T-355, `Config.Locales`): every UTF-8
`LANG` and `LC_*` in `defaults` and in each account over them, as spelled
with the codeset written `UTF-8` (`ca_ES@valencia` as it is), sorted, with
`en_US.UTF-8`; `C`, `POSIX` and `C.UTF-8` need none. They go to the
`LOCALES` build argument, whose loop takes one Debian's
`/usr/share/i18n/SUPPORTED` lists as UTF-8 with or without its codeset
(`de_DE.UTF-8`, `vi_VN`, `ca_ES@valencia`), writes it to `locale.gen` as
spelled, and stops the build on any other (`de_DE@euro` is ISO-8859-15).
The tag (`Config.DefaultImage`) hashes the Dockerfile and, past
`en_US.UTF-8` alone, the locales, so a locale named after a build is
another image that `Ensure` asks to build rather than run in C. A locale
written wrong (`de_DE`, `German`) is refused by `NewTarget` and
`NewSignIn`, naming the first account and variable in order, before any
container is made. A container made from other settings whose new image
isn't built yet (`imageThere`) is kept as it was, in the reconcile loop
and in `up`, and the loop says once an image to build it (`imageMissing`),
rather than removing every idle container and making none: so after an
upgrade that changes the Dockerfile, `image build` is run once.
`TestConfigLocales`, `TestDefaultImageFollowsTheLocales`,
`TestDockerfileLocaleLoop` (the loop run against a part of trixie's
SUPPORTED in `testdata/debian-SUPPORTED`),
`TestCtrReconcileKeepsAContainerUntilItsImageIsBuilt`.

## Security

- The docker socket is the host's root, unless rootless (the owner's
  platform). The containers' settings come from the user's own file.
- Docker Desktop is refused (`HostOK`): it hands a container's connection
  to `host.docker.internal` to the host as from 127.0.0.1, so a container
  reaches the gateway without a key (spike 3). A Mac needs an internal
  network and a sidecar first (T-312).
- Each container mounts only its own account's folder and run folder, and
  is on a network of its own with no way out but magpie's proxy; the
  guard holds docker to that (see The guard in front of docker).
- `image` and `network` are checked as docker names, never a flag; the
  `host`, `none`, `bridge` and `default` networks are refused.
- Labels (`magpie.claude.account`, `magpie.spec`) stay on the host.

## Known limits

- Rootless docker (see Rootless docker) is tested with a fake docker and
  nsenter only: that a container reaches the listener made in
  RootlessKit's namespace at its internal network's gateway, and that
  uid 0 writes the account's folder, are checked on a real host in
  H-012. Under uid 0 the container's `id` says root, not `user`.
- The fence is iptables' (nft through iptables-nft, or legacy); a
  firewall that rewrites the filter table on its own (firewalld reloading,
  `iptables-restore` of a saved set) takes it out until the next run's
  `Ensure` or Reconcile's next look (10 minutes) puts it back, and a
  network removed by hand keeps its chain until that look. Between the
  two, a run already in the container is open to this computer, and
  containers come back from a reboot (`--restart unless-stopped`) before
  any fence is up, until magpie starts.
- The fence covers what comes in on the network's bridge to this
  computer (INPUT); a rootful daemon's published ports of other
  containers are DNAT'd before it and stay as docker sets them (the
  ECS check found them closed already).
- A container still running with Phase 2's settings keeps its shared
  network, with a way out, until it is idle and Reconcile makes it again.
- Through a proxy of the user's, a name is resolved by that proxy: one
  that resolves to a private address there is reached at its port 443.
- The shared network of Phases 1 and 2 (`<network>` itself) is left
  behind: the guard removes only the accounts' own. `docker network rm`
  it by hand.
- The bridge still copies, cuts and writes a container account's
  sessions on the host (`copySession`, `cutSessionWhere`,
  `replaySession`), inside its folder (see The account's folder), and
  `claudeSavedDir` still puts a sign-in there from logins.json: not in the
  container, so racing a Claude Code that writes the same file. A folder
  made from logins.json for a container account gets no `oauthAccount`
  in its `.claude.json` until Claude Code writes one (its plan's name is
  the saved profile's meanwhile).
- A state folder dockerd-rootless.sh didn't make (RootlessKit started by
  hand with another `--state-dir`) isn't found: such a daemon's runs are
  refused, and `callback` alone doesn't stand in for it.
- A rootless daemon restarted leaves its old namespace's listeners open
  (and with them the namespace) until magpie restarts.
- A shim's docker CLI reaches the daemon through the gateway's guard; a
  gateway that restarts mid-run takes the guard, and the run's stream,
  with it (the lease then ends the run inside).
- A container's room is sized by its memory alone; `claudeRunsMost`
  bounds this machine's runs only. Each run in a container still has its
  shim and a docker CLI on this machine, outside any room.
- That Claude Code passes a proxy's `user:key` from its address is
  checked on a real host in H-012.

### What a container does not separate

A container separates an account's disk identity from this computer's and
from every other account's: its config folder, `.claude.json` and userID,
history, token, home and hostname are its own (the default home
`/home/dev` and hostname `devbox` are the same in every container unless
`claude-containers.json` sets them). It does not separate the machine's
or the network's identity, which the host and every account's container
share:

- **Egress IP.** Without a proxy, every account leaves through this
  computer's network, so the address Anthropic sees is this computer's
  (Alibaba Cloud on ECS). The lever is Claude's proxy — the account's
  own, else the subscription's, else the global one — which a container
  run's only way out, magpie's proxy, carries through (`ctrProxied`,
  `claudectr.Proxied`).
- **Kernel, CPU and clock.** A container shares the host kernel: `uname`,
  `/proc/version`, the `/proc/cpuinfo` hypervisor bit, the clock and
  `/sys/hypervisor/uuid` are the host's. `/etc/machine-id` is the image's
  (not the host's and not each account's).
- **DMI.** `/sys/class/dmi/id` is the host's firmware: `sys_vendor` and
  `product_name` are the host's own Alibaba Cloud values on ECS, the same
  in every account's container as on the host. magpie does not mask them
  (see below), so anything else in a container — or a `cat` there — reads
  the host's values.
- **Claude Code version and TLS.** Every container runs the newest build
  in the one tools folder, so the version and TLS fingerprint are the
  same for every account.

Claude Code does not read DMI. Traced on 2026-12-17 with Claude Code
2.1.337 (the Linux arm64 build the tools folder holds) in a Debian
trixie-slim container on Docker Desktop's Linux VM, using
`strace -f -e trace=openat,open,openat2,statx,newfstatat,access,readlink,readlinkat`:
`claude -p "say hi"` (2,195 traced calls), `claude doctor` (711) and
`claude --version` (21) made no open, stat, access or readlink call on
`/sys/class/dmi/*`, `/sys/firmware/dmi/*` or `/proc/cpuinfo`. They tried
to read `/sys/hypervisor/uuid` (the deployment-environment check: a prefix
`ec2` means AWS), which was missing in that container, so failed opens
were traced too; they read `/proc/version`, `/etc/os-release`,
`/.dockerenv` and `/etc/machine-id`. The binary has no `sys_vendor` or
`product_name` path at all; its only DMI paths are
`/sys/class/dmi/id/bios_date` and `bios_vendor`, in the bundled
`gcp-metadata` Google Cloud residency check, which neither a run nor
`doctor` reaches (the interactive mode was not traced). So magpie adds no
mount or tmpfs over `/sys/class/dmi/id`: the files stay the host's, and
none of these runs sends them.

## Verification

```
go test ./internal/claudectr ./internal/gateway -run 'Ctr|Shim|Wrapper|Ensure|Config|Create|Rewrite|Health|Rootless|Fence|TargetMarks|RemoveSession|CopySession'
go test ./internal/provider ./internal/netproxy -run 'Ctr|ClaudeDir|ClaudeMarks|ClaudeAccountFile'
go test ./internal/gui -run 'ClaudeCtr|EveryRouteIsNamed'
BROWSER=chromium node --test internal/gui/tests/claude-containers.test.cjs
GOCACHE=$(go env GOCACHE) DOCKER_HOST=$(docker context inspect -f '{{.Endpoints.docker.Host}}') \
  go test -tags ctrreal -run CtrReal ./internal/claudectr
```

The unit tests use a fake docker on PATH that runs the wrapper (and a
sign-in's Claude Code) on this machine, with only the `-e` names' values; `TestCtrHooksPresent` fails when
a hook line in the bridge's files is gone. The `ctrreal` tests make a real
container (debian:trixie-slim, a stand-in Claude Code) through the guard
and check the environment, the work folder, the uid, a SIGTERM's end and
a lease's, a sign-in's one-off container, what the guard refuses, and
that the container reaches nothing out on its own, and on a Linux host
that it reaches a listener let through its fence but not one on every
address (`TestCtrRealFenceStopsTheHost`, `TestCtrRealFenceRulesHere` as
root). `fence_test.go` holds the rules against a stand-in table that
fails whenever INPUT jumps to a chain not ending in a DROP, and
`TestFenceJumpPutFirstAgain` displaces the jump as another program would.
`guard_test.go` puts a
fake daemon behind the guard and sends it each refused request.
