# Operations

This page is the reference for running pco: the daemon and its units, what the daemon does
in each cycle and when it holds back, what a reboot does, how to read its output from a
script, the environment variables, upgrades, pco on [a cluster](#a-cluster) and its lease, and
what differs in [the appliance](#the-appliance). The settings are in [Settings](settings.md),
every path in [Files](files.md), and every problem line in [Problems](problems.md).

## The daemon and its units

The package installs six systemd units, in `/usr/lib/systemd/system`.

| Unit | What it does |
|---|---|
| `pco.service` | The daemon, [`pco daemon`](cli/pco-daemon.md). It is of type `notify`, restarts after 5 seconds when it stops, and has 150 seconds to start. Its watchdog is 90 seconds: the daemon pings it while its cycles make progress, in an agent container while the checks of its agent run on time, and a daemon whose cycle or check hangs is restarted (see [the lease](#the-lease)). It starts after `network-online.target`, `pve-cluster.service`, `corosync.service`, `pveproxy.service` and `pco-netns.service`, so that it stops, and gives the lease back, before them, and the only unit ordered after it is `pco-web.service`: no connector waits for it. It does not wait for the guests, and they do not wait for it, those managed by HA included. |
| `pco-egress.service` | Loads the egress filter by running `pco egress load`, a hidden command that puts the table in place with the resolvers of the node and no targets, and exits. It is a one-shot unit that stays active, and it is ordered before `pco.service`. Setup enables and starts it, so the table is loaded at every boot, also before a connector exists, and uninstall disables it. The connector units require it, so starting a connector starts it too. Do not restart it to load the table again: every connector restarts with it. `pco egress load` does that. |
| `pco-cloudflared@<tunnel id>.service` | The connector of one tunnel, `cloudflared` with the files of the tunnel. The daemon starts and stops these, one for each tunnel. They require `pco-egress.service`. |
| `pco-web.service` | The web interface, [`pco web`](cli/pco-web.md). It runs as the user `pco-web`, starts after `network-online.target`, `pve-cluster.service` and `pco.service`, restarts after 2 seconds when it stops, and reads its address from `/etc/default/pco-web`. `pco setup` enables it, unless it is given `--no-web`. An upgrade of the package restarts it if it ran. |
| `pco-netns.service` | Brings back at boot the network namespace `pco` and the legs through which pco reaches a network the node has no address in, from what the daemon last applied. It is a one-shot unit that stays active, ordered before `pco.service`, the connectors, `pve-guests.service` and `pve-ha-lrm.service`, and it has no stop action; [below](#the-gateway-unit) says what that means. |
| `pco-net.service` | For the appliance only; nothing starts it on a host. It runs `pco net load`, a hidden command that puts the dummy device, the route and the table that keep the appliance's service prefix to itself in place, before the network and before `pco.service` and the connectors, which require it in the appliance. Do not restart it to load them again, as `pco.service` and every connector restart with it: `pco net load` does that. |

Who each runs as, and the sandbox of its unit:

| Unit | Runs as | Sandbox |
|---|---|---|
| `pco.service` | root | `ProtectHome`, `PrivateTmp`, `ProtectKernelModules`, `ProtectControlGroups`, `LockPersonality`, `ProtectProc=invisible`, and no core dump, as its memory holds the tokens. No more: it needs systemd, nftables, raw sockets, `/var/lib/pco` and `/etc/pve`. |
| `pco-egress.service`, `pco-netns.service`, `pco-net.service` | root | None: each puts its tables, namespace or routes in place and exits. |
| `pco-cloudflared@<tunnel id>.service` | `pco-connector` | No capabilities, `NoNewPrivileges`, a read-only system, no home, devices or other users' processes, the system calls of `@system-service`; [Security](security.md#what-runs-with-which-rights) has the list. |
| `pco-web.service` | `pco-web` | No capabilities, `NoNewPrivileges`, a read-only system but `/run/pco`, no home or devices, the system calls of `@system-service` without `@privileged` and `@resources`, IPv4, IPv6 and unix sockets only; [Security](security.md#the-process-and-what-it-can-reach) has the list. |

### The gateway unit

`pco-netns.service` exists for the networks pco reaches through a leg of its own
([Networking](networking.md#the-namespace-on-the-host)). `pco network attach` and
`pco network managed enable` enable and start it with the first network, and the last network
detached disables it, which takes nothing down: the namespace stays until `pco uninstall`. At
boot it brings the namespace back from the cache the daemon writes after every change,
`/var/lib/pco/netns/gateway.json`: the legs, their service addresses, the sticky entries and
the guard of the managed network, before `pve-guests.service` starts the guests, so that a
guest behind a leg is reached as soon as it is up.

The unit has no stop action, so `systemctl restart pco-netns` is safe at any time: it brings
up only what is missing and leaves the legs, the translations and the open connections as
they are. An upgrade of the package does the same when the unit is enabled, and a namespace
that is gone comes back by that restart alone, as the daemon cannot make it from its sandbox.
[`pco netns status`](cli/pco-netns-status.md) compares the namespace with the cache and exits
1 on a difference.

The connectors keep running when the daemon stops, restarts or is upgraded. pco is never in
the data path: a request goes from Cloudflare's edge to a connector and from there to the
guest, and none of it passes through the daemon. If the daemon is down, published routes
keep working; what stops is everything that needs a decision: new routes, withdrawals, and
the removal of records. The egress table stays in the kernel as the daemon left it, with its
targets, but nothing loads it again if something removes it: `pco egress load` does.

The daemon waits for the cluster filesystem when it starts. Its first step is to read the
Proxmox token from `/etc/pve/priv/pco`, and if `/etc/pve` is not mounted yet it tries again
every 10 seconds for two minutes, and then gives up and exits, which systemd answers by
starting it again. It also takes an exclusive lock on `/var/lib/pco/daemon.lock`, so a
second daemon, whether started by hand or by systemd, refuses with `another pco daemon is
running on this node`.

A connector listens for metrics on `127.0.0.1`, on the lowest port from 20300 that no other
connector uses; the daemon reads its `/ready` endpoint to tell whether it is connected.

After a reboot the connectors start with an egress table that has no targets, so a published
hostname answers 502 until the daemon's first cycle has got a complete listing from Proxmox,
verified the routes and given the filter their targets (see [Security](security.md)). The
daemon starts after `pve-cluster.service` and `pveproxy.service`, and the addresses are verified
up to 32 at a time, so the time to the first serve grows with their number.

With a network attached, `pco-netns.service` is ordered before `pve-guests.service`: the
legs, the translations and the sticky entries of the managed guests are back before the
first guest starts, and the DHCP server of the managed network listens before the daemon
tells systemd it is ready, so a virtual machine on `pconet` gets its address at its boot. The
daemon itself is not ordered before the start of the guests, so Proxmox may still be starting
them when the first cycles run. A guest that does not run yet is listed as stopped, and a
route that was served before the reboot is withdrawn with the reason `guest is not running`:
its hostname answers 503 and its DNS record stays. The route is served again in the first
cycle that finds the guest running and its address verified, which for the guests that start
last is some cycles after the daemon's first. A VM whose address comes from the guest agent
has it only once the agent runs in the guest.

The next diagram shows what a reboot does, from the units that start to the first route that
is served again, and where a visitor sees what.

```mermaid
flowchart TD
    boot["Boot: systemd starts the enabled units"]
    boot --> egress["pco-egress.service runs pco egress load: the table lets the connectors reach the resolvers and the edge of Cloudflare, and no targets"]
    boot --> netns["pco-netns.service, where a network is attached, brings back the namespace, the legs and the service addresses as last applied, before pve-guests starts the guests"]
    egress --> conn["The connectors start; they require the egress unit"]
    egress --> daemon["pco.service starts, after pve-cluster, pveproxy and pco-netns"]
    netns --> daemon
    conn --> r502["A visitor gets 502: the filter refuses every target"]
    daemon --> wait["Waits for /etc/pve, every 10 seconds for two minutes, else exits and systemd starts it again"]
    wait --> first["First cycle: complete listing from Proxmox, addresses verified 32 at a time, targets given to the filter"]
    first --> served["A route whose guest runs and whose address verifies is served: its 502 ends"]
    first --> late["A guest Proxmox has not started yet is listed as stopped: its route is withdrawn, 503, record kept"]
    late --> again["Served again in the first cycle that finds the guest running and its address verified"]
```

## Where the state lives

The state is a set of small JSON files, one for each object, in three roots: `/etc/pve/pco`
for what the cluster shares and is not secret, `/etc/pve/priv/pco` for the secrets, and
`/var/lib/pco` for the state of this node. [Files](files.md) lists every file, with what
writes it, its mode and whether to back it up. The daemon never creates the shared roots,
only `pco setup` does, and it checks that the cluster filesystem is mounted before it
touches them. Do not edit the files by hand, except the settings.

## The cycle, in plain words

The daemon runs a cycle every `pollInterval` (10 seconds by default), and at once when you
ask: [`pco sync`](cli/pco-sync.md), `pco apply`, `pco adopt`, or when a credential is added. In each cycle it:

1. Reads the settings, the install, the node registry and the writer identity.
2. Asks Proxmox for every guest and reads the configuration of the tagged ones and of those a
   manual route names. The others are read again only every five minutes. The addresses a
   guest reports are cached for a minute.
3. Reads the routes out of the Notes of the tagged guests and applies the hostname policy
   and, in approve mode, the approvals.
4. With the managed network enabled, decides for each guest whether it gets a card on it,
   keeps it or loses it after the grace, acts on the cards no attachment explains, and adds
   and removes the cards, under the gate of the writer below
   ([Networking](networking.md#managed)), so that a card added now is a candidate address in
   this cycle. Then it reads the zones of every credential and settles the claims: which guest
   holds each hostname.
5. Verifies the address of each route that holds its hostname, up to 32 at a time, with
   15 seconds for each (see [Identity](identity.md)), and holds back what is below
   `identityMinimum`. Routes on the same address of a guest share one check. A proof the
   watch of the network vouches for is not made again until it is `reverifyInterval` old;
   see below. A guest behind a leg is proven through it. Each winner reached through a leg
   is then mapped to its service address, and the gateway is given the legs, the
   translations and the pinned MACs, before anything is written at Cloudflare; a gateway
   that cannot be programmed holds the tunnel run.
6. Plans the state at Cloudflare: one tunnel for each account that holds a zone with routes,
   a rule for each route, with the service address of a target behind a leg, a 503 rule for
   each hostname that is claimed and not served, and a proxied record for each hostname.
7. Gives the egress filter its targets: those it verified and those a confirmed tunnel
   configuration still uses, less the addresses that lost their proof (see
   [Security](security.md)). This comes before anything is written at Cloudflare.
8. Unless something holds the cycle, brings Cloudflare in line: creates the tunnel if it is
   missing, writes its configuration and reads it back, starts or restarts the connector,
   and creates or retargets DNS records, and removes the ones that are no longer wanted.
9. Publishes what it found, which is what `pco status` shows.

The numbers in the diagram are those of the list. It shows where a cycle can end early, and
what runs beside it.

```mermaid
flowchart TD
    trigger(["Every pollInterval, or at once: pco sync, pco apply, pco adopt, a new credential"])
    trigger --> read
    subgraph look["Steps 1 to 5: each can hold the cycle"]
        read["1. Read the settings, the install, the node registry and the writer identity"]
        guests["2. List the guests, read the Notes of the tagged ones"]
        routes["3, 4. Read the routes, apply the hostname policy, settle the claims"]
        verify["5. Verify each address, hold back what is below identityMinimum"]
        read --> guests --> routes --> verify
    end
    verify --> plan["6. Plan the state at Cloudflare"]
    plan --> filter["7. Give the egress filter its targets"]
    filter --> write["8. Tunnels, then connectors, then DNS records"]
    write --> publish["9. Publish the state: what pco status shows"]
    look -.-> hold
    filter -.-> hold
    write -.-> hold
    hold["A hold: nothing more is changed at Cloudflare or on the connectors. The problems say why, and the next cycle tries again"] --> publish
    table[("Egress table in the kernel")]
    filter --> table
    watch["Watch of the network: a served address whose MAC moves"] --> table
    keeper["Keeper: every 30 seconds, and when nftables reports a change"] --> table
```

Two things run beside the cycle. A watch of the network reacts to a served address whose
MAC moves, without waiting for the next cycle. A keeper checks the egress table every 30
seconds and whenever nftables reports a change, and loads it again when it is gone or
changed. [Security](security.md) describes both. With a network behind a leg the keeper
checks the gateway the same way, every 30 seconds and on every link or route change the
kernel reports, and gives a managed guest's port its sticky entry the moment the port
joins `pconet`; with the managed network the daemon also runs the DHCP server on its leg and
listens there for a card no lease knows ([Networking](networking.md)).

Three kinds of change wait for one more thing: a new service address, a card on the managed
network and its lease are made only in a cycle in which the daemon knows it is the writer,
which is to say the writer identity was read, the previous cycle's tunnel run found it in
order, and `leader.json` still names it right before the write. After a start that is one
cycle later, and the routes concerned hold meanwhile with the reason in their state. What
exists is used at once, and what restricts, a card's link set down, a card removed after its
grace, a service address released, never waits.

### How often an address is checked on the wire

Checking an address takes the time of an ARP exchange, about 600 ms, which is what a cycle
of many routes waits for. So an address is checked once in a cycle however many routes
point at it, and a proof at `port` stands, in later cycles, for as long as the watch of the
network vouches for it. Each cycle still checks what needs no wire, the denylist, the
addresses of the nodes and the MACs of the other guests, and connects to the port. The
address is checked on the wire again in the next cycle when:

- the watch reported its MAC moved;
- the configuration of its guest changed, or the guest stopped, or moved to another node;
- its address comes due: once in every `reverifyInterval` (a minute by default), at a time
  each address takes from its own, so that the addresses proven in one cycle come due a
  share in each of the cycles that follow;
- the port did not answer, which has the address checked again in the same cycle;
- the proof is at `observed`, or placed the MAC on no bridge: the watch cannot see it move;
- the watch is not running: it could not start, the node is not Linux, or it started
  after the proof was made.

A new address is checked in two cycles in a row: the watch has it only after the first.
With the defaults and 1000 routes, each cycle checks about a sixth of the addresses on the
wire, which takes about 4 seconds; a cycle that checks every address, as one does while the
watch is not running, takes about 20 seconds.

### What Cloudflare's rate limit costs

Cloudflare allows a user 1200 requests in 5 minutes, whatever token they come with, and says
in every answer how many are left and when the count starts again. pco spends at most
`cloudflareBudget` of them for each credential, 1000 by default, which leaves 200 to the
dashboard and other tools: when Cloudflare says that fewer are left, pco keeps to that, and to
a lower limit Cloudflare names. Credentials of one Cloudflare user share the 1200, so give two
such credentials budgets that add up to no more.

A cycle reads each zone once, every record of it in one request up to 5000 records, and
decides from that listing which names to create, which to point at the tunnel again and which
are held by a record of someone else. A record costs one request to create; a change to one,
a removal and an adoption read the name again first.

A cycle does not wait for the budget for long. When the next request would wait longer than
20 seconds, the cycle writes nothing more, ends, and its state says how many changes wait,
in this form:

    11 changes wait for Cloudflare's rate limit

The cycles that follow make them once there are requests to spare. Until then their reads
are refused too, and they say so in one line,

    the tunnel of account <id> and the listing of zone <name> wait for Cloudflare's rate limit

and nothing is removed. The plan is the same in every cycle, so nothing is lost. An adoption
that replaces a record is begun only while there is room for its three requests: the delete,
the create, and the put-back should the create fail.

A first start of 1000 routes thus costs about 1015 requests: a few for the tunnel, a listing
of the zone and a create for each record. The first cycle makes about 990 of the records in a
few seconds, and the rest follow about 5 minutes later, when Cloudflare starts its count again.
An idle cycle costs three requests: the tunnel, its configuration and the listing of the
zone.

The zones and accounts of each credential are listed every five minutes, and each token is
checked again once a day. With the accounts, every five minutes, the daemon also reads the
run token of each tunnel again and lists the connectors Cloudflare shows on it: two calls
for each tunnel, on top of the two listings of each credential. A run token that changed,
as after its secret was rotated, is written to the connector's token file and the connector
is restarted with it. When a connector logs that Cloudflare refuses its token, the token is
read again at once, once for each refusal, and every 30 seconds while a read fails. While the
configuration of a tunnel is not yet seen running, or a connector that pco does not run is
shown on it, its connectors are listed every 30 seconds. The listing of the connectors goes
on in a cycle that holds, every five minutes; see [Security](security.md).

### Observe-only until `pco apply`

A new install, and one after `pco setup --recover`, is in observe-only mode. The daemon runs
every step up to the plan, shows what it would do (`pco plan`, where every action is held
by `observe mode`), and changes nothing at Cloudflare: no tunnel, no configuration, no
record, no connector. `pco apply` leaves the mode. To go back, set `observeOnly` to `true`
in the settings.

### Holding back

The rule of the daemon is that missing information is never taken for an empty answer. When
a step cannot be sure, the cycle holds: it changes nothing at Cloudflare and on the
connectors, `pco status` says why in its problems, and the next cycle tries again. The
daemon holds when:

- the settings, the install, the claims or the other state cannot be read, or the cluster
  filesystem is not mounted;
- the inventory of Proxmox is incomplete: a listing or a configuration could not be read, a
  guest is of an unknown kind, or the cycle was cut short. A partial inventory never leads
  to a removal;
- there is no Cloudflare credential, or a credential has not listed its zones since the
  daemon started (`credential <id>: its zones are not listed yet`): that holds the whole
  cycle, for every account, until its zones are listed or it is removed. It is what a
  token that was revoked or expired before a restart does, even if it is not the one that
  serves your zones (see [Cloudflare token](cloudflare-token.md));
- a zone is in doubt: seen through several credentials with no pin when none of them served
  it alone before, pinned to a credential that does not see it, gone from its credential's
  listing, or refused its DNS by the credential that serves it (see
  [Troubleshooting](troubleshooting.md#a-served-zone-whose-dns-is-refused)). That freezes the
  account of the zone, and not the whole cycle;
- there is no writer identity, or the writer is stale or foreign (see
  [Troubleshooting](troubleshooting.md));
- on the host, the cluster is not quorate, this node does not hold the lease, the lease is
  fenced, or the controller only observes because the store is older than what the agents
  remember or was made in another cluster (see [the lease](#the-lease)): then nothing at all
  is written, to the store as well;
- the guests that hold hostnames drop out of Proxmox's listing in numbers that look like a
  failure and not like their removal. Proxmox lists none of them, or more than five and
  more than 30 per cent are gone: this is what an API token that lost its privileges looks
  like, and the cycle holds until they are listed again or `pco apply --confirm-deletes`
  says they were removed on purpose;
- the egress filter cannot be given its targets, or its table cannot be loaded again after
  it was changed outside pco: the cycle then reads Cloudflare and writes no tunnel
  configuration until it can, because a rule must not send a connector to a target it
  cannot reach;
- the gateway cannot be programmed with the legs and the service addresses of this cycle
  (`programming the gateway: <error>; no tunnel configuration is written until it is
  programmed`), for the same reason: a rule must not name a service address the gateway
  does not forward. A namespace that is gone is the usual cause, and
  `systemctl restart pco-netns` brings it back.

### Grace periods and the mass delete guard

pco removes a DNS record only after its hostname has been unwanted for the whole grace
period (`grace`, 60 seconds by default), which the daemon watches continuously: a stretch
in which it did not look, longer than two minutes, such as an outage of the daemon,
starts the grace again. Right before it deletes, it asks Proxmox once more whether any guest
still publishes the name. A claim is kept for the same grace when its holder stops asking
for it, so that a restart or a short edit of the Notes loses nothing, and then it goes to the
guest that has waited longest, or is released.

The mass delete guard holds deletes when many are pending at once. If more than 5 records
of this install are being removed, and more than 30 per cent of its records, none of them
is deleted until you confirm: `pco plan` lists what waits, and

    pco apply --confirm-deletes

shows it again and asks. What you confirm is exactly what was listed: the daemon refuses
when it changed in the meantime, and you look again. The same confirmation covers guests
that Proxmox no longer lists, zones that left their listing, and tunnels that no credential
sees. It needs a terminal, or `--yes` in a script.

Requests such as an adoption or a confirmation are one-shot: they wait for a run that can
make them, and expire after five minutes with an event.

## Events and logs

    pco events --since 10m

lists what changed, oldest first: routes that changed state, conflicts, what was applied at
Cloudflare, holds that began or ended, problems that appeared, what happened to the egress
filter, and what admins did. Each event has a time, a level (`info`, `warn`, `error`), a
kind, a subject and a message. The kinds are `route`, `conflict`, `action`, `problem`,
`claim`, `rollout`, `writer`, `admin`, `credential`, `hold`, `egress`, `connector`,
`identity`, `web`, `net`, `managed` and `network`, and on a cluster `node`, `lease`, `enrol`,
`placement`, `attestation`, `block`, `rotation` and `audit`; [Problems](problems.md#event-kinds)
says what each one reports, and `pco events --kind <kind>` lists one.
`--since` takes a duration such as `10m` or a time in RFC 3339 form. The daemon keeps the
last thousand events since it started; the journal has all of them, and the event log file
keeps the recent ones.

The events of the kind `egress` say that the filter was switched off or on, that its table
was changed outside pco and loaded again, and that the MAC of a served address moved, with
what came of the verification that followed.

The daemon logs to the journal as JSON lines:

    journalctl -u pco

Events are logged too, with the field `event`. To change the level, give `pco daemon` the
flag `--log-level` (`trace`, `debug`, `info`, `warn` or `error`) in a drop-in of the unit.
`systemctl edit pco` opens one, and the lines to put in it are

    [Service]
    ExecStart=
    ExecStart=/usr/bin/pco daemon --log-level debug

The empty `ExecStart=` clears the one of the package; without it systemd refuses a second
command. Then run `systemctl restart pco`; the connectors keep running. They log to the
journal under their own units.

## Exit codes and `--json`

Every `pco` command that asks the daemon exits with one of three codes.

| Code | Meaning |
|---|---|
| 0 | All is well. |
| 1 | The command ran and found something to look at: problems in the state, or an egress filter that does not confine the connectors (`pco status`), a failed check (`pco doctor`), a failed step (`pco diagnose`), a filter that is off, not loaded or changed (`pco egress show`), a request the daemon refused, or any other failure. |
| 2 | The command could not ask the daemon: it is not running, its socket refused the connection, no answer came in time, or the answer could not be read. Run as root with the daemon not running, `pco doctor` makes the checks that need no daemon instead and exits by what it finds. |

`pco routes`, `pco plan`, `pco events`, `pco claims list` and `pco guest list` print what
they find and exit 0. `pco doctor` exits 1 for a failure and not for a warning, and
`pco diagnose` for a failed step and not for a skipped one.

With `--json`, the commands that print an answer of the daemon (`status`, `routes`, `plan`,
`events`, `claims list`, `guest list`, `diagnose`, `doctor`, `credential list`, `add` and
`check`, `settings show` and `apply`, `route manual list` and `add`, `network list`,
`candidates`, `probe` and `show`) print it as the daemon sent it, re-indented, with control and bidirectional
characters escaped. On a command that has no answer to print, such as `setup` or `apply`,
`--json` is an error.

`pco routes --json` and `pco plan --json` print the whole state, the same document as
`pco status --json`, so that a script finds the fields in one place. The state has these
fields:

| Field | Content |
|---|---|
| `at`, `finishedAt` | When the last cycle began and ended. |
| `node`, `digest` | The node the daemon is registered as, and a name of what the state holds that leaves out every time in it: two cycles over the same world have the same digest. |
| `mode` | `observe` or `enforce`. |
| `complete` | Whether the inventory of Proxmox was complete. |
| `profile` | `host` or `appliance`. |
| `identity`, `epochDrawnAt` | In the appliance: what the last self-identification found (`vmid`, `node`, `ok`, `why`, `copy`, `copies`, `tenants`, `exposed`, `checkedAt`), and when this process drew a new writer epoch after a start of the container. |
| `segments` | The segments routes at `observed` were proven on, and those acknowledged. |
| `routes` | One object for each route: `hostname`, `owner`, `state`, `level`, `reason`, `service`, `zone`, `warnings`, `guest`, `candidates`, and where they are known `accountId`, the planned ingress `rule`, and the `path` its address was proven on: `node`, `bridge`, `vlan`, `port`, `mac`, `verifiedAt`, the time of the proof last stored, and `since`. On a cluster also the `placement` (`tunnel`, `kind` `shared` or `pinned`, the `node` it is pinned to and `why`, and a `move` under way) and the `replicas`, how each node of its tunnel fares with the target: `node`, `level`, `attested` and `attestedBy` for a port proven through another node's attestation, `ok`, `reason` and `inSet`. |
| `zones` | The zones as the last cycle used them: `name`, `id`, `status`, `accountId`, `state` (`served`, `frozen`, `left out` or `not served`), the `credentials` that list it, the one it is `servedBy`, the one it is `pinned` to, those whose listing lost it (`stale`) or that may not read its DNS (`excluded`), and `frozenWhy`. |
| `issues` | Problems in the Notes and the settings: `guest`, `line`, `col`, `msg`. |
| `tunnels`, `connectors` | The tunnels and the state of their connectors. `unchecked` on a tunnel says the last cycle did not look at Cloudflare, and `leftAsIs` that the tunnel is left as it is for a reason of its own, which `held` gives, as a frozen account. A connector has the `connectorId` its `/ready` gives, and `tokenRefused` or `metricsPortHeld` when its journal says Cloudflare refuses its token or another process holds its metrics port. |
| `rogueConnectors` | The connectors Cloudflare lists on a tunnel of the install that pco does not run: `tunnel`, `tunnelId`, `accountId`, `id`, `originIp`, `version`, `since`. |
| `admission`, `gateTagged` | The admission mode, and how many guests, templates included, carry the gate tag. |
| `credentials` | The credentials and the report of their last check. |
| `actions`, `conflicts`, `lost` | The pending actions, the records of someone else in the way, and the names that lost the marker. |
| `problems` | What the daemon found wrong, as text. |
| `waiting`, `offer` | What waits for a confirmation. |
| `unapproved` | The guests that wait for an approval: in approve mode, and in either mode for what holds a route at `observed` or on a soft-denied address. |
| `hold`, `writerVerdict` | Why the last cycle did not check Cloudflare, and what it found of the writer. |
| `egress` | The egress filter as the daemon last found it: `state` is `on`, `off`, `not loaded` or `changed`, and `since` says when the admin switched it off. Absent until the daemon has looked. |
| `lease` | On a host, the lease as this node sees it: the node that holds it, its agent address and generation, whether it is valid and how old its last refresh is, and why it is fenced or behind. Absent in the appliance. |
| `nodes`, `cluster` | On a cluster, the nodes of the registry as the controller's last cycle found them, the same as `pco node list --json`, and the cluster: its quorum, members and quorum device, the coverage of the forwarding-table watches, an upgrade not finished, a rotation under way and the addresses blocked on every node (`cluster.blocks`). `nodes` is `[]` on a node alone. |

A script should read the fields and not match the text. The messages in `problems`, `held`,
`reason` and `msg` are for people and can change; the field names, the route states and the
levels are the contract. A field that is added later is added next to the others and does not
change those that are there.

The route states are `active`, `unreachable`, `withdrawn`, `conflict`, `no-zone`, `held`,
`rejected` and `frozen`. `pco routes --state <state>` shows one of them.

## Networks behind a leg

A network the node is not on is attached with `pco network attach`, which puts a leg of pco's
own there, and the managed network, pco's own SDN vnet `pconet`, is made with
`pco setup --managed` or `pco network managed enable`; [Networking](networking.md) is the
page, and the guides take one task each. What an operator meets of them day to day:

- **`pco status`** has a `Managed:` line while the managed network is enabled, and the
  problems of the gateway and the managed network; **`pco routes`** shows in `VIA` how each
  route is reached and in `SERVICE` the service address of one behind a leg;
  **`pco network list`** and **`pco managed status`** show the networks and the cards.
- **The settings** `managed.consent`, `managed.subnet`, `managed.detachGrace` and
  `managed.acceptFirewallImpact` are the keys of one object; [Settings](settings.md#managed-network)
  has them. The subnet can be changed only while the network and its leases do not exist.
- **The events** of the kinds `network` and `managed`: [Problems](problems.md#event-kinds).
- **The store** keeps the networks, the service addresses, the leases, the consents and the
  cards in `/etc/pve/pco`, and the cache of the gateway in `/var/lib/pco/netns`;
  [Files](files.md) lists them. Edit none by hand.
- **`pco netns status`** on a host compares the namespace with the cache and exits 1 on a
  difference, and `systemctl restart pco-netns` puts it right; in the appliance
  [`pco net show`](cli/pco-net-show.md) does the same for the service prefix, and `pct config <vmid>` on the node shows the cards.
- **`pco uninstall --detach-managed`** removes the cards pco attached before the SDN zone and
  vnet go; without it the zone is kept while any guest has a card on `pconet`.

## Settings

The settings are one file, `/etc/pve/pco/meta/settings.json`, which
[`pco settings show`](cli/pco-settings-show.md) and
[`pco settings apply`](cli/pco-settings-apply.md) read and save, as the web interface does. [Settings](settings.md) lists
every one, with its default, its range, when a change takes effect, and what the daemon says
about a file it cannot use.

Both save the settings at the revision they were read at, so that two admins, or an admin and
a script, never write over each other's change without seeing it: a save of settings that
changed in between is refused, and they are read again. Every save is an event of the kind
`admin` with the settings that changed and who saved them.

## Manual routes

A manual route publishes a hostname that no Notes name, to a guest or to an address inside the
setting `manualCIDRs`. Root makes and removes them on the node, and an admin in the web
interface, which also changes one in place:

    pco route manual add status.example.com --address 10.0.5.20 --port 9000
    pco route manual list
    pco route manual remove <id>

Each is a file of `/etc/pve/pco/routes/`, which the daemon reads in every cycle, and owns its
hostname as `manual/<id>`. [Publish a route by hand](guides/manual-routes.md) has the steps,
and [Identity](identity.md) what a manual route proves.

## Environment variables

The commands read a few variables, and each is read where its row says. The daemon takes
its variables from its unit: `systemctl edit pco` opens a drop-in, and its `Environment=`
lines are what it sees. `pco web` takes its own from `/etc/default/pco-web`, which its unit
reads, and the installer script from the environment it is run in.

| Variable | Read by | Meaning | Default | For production |
|---|---|---|---|---|
| `PCO_PROFILE` | `install.sh` | `host` or `appliance`: where pco is installed. `--appliance` and `--profile`, wherever they stand among the arguments, win over it. | `host`; on a terminal and without `--yes` the script asks | yes |
| `PCO_VERSION` | `install.sh` | The release to install, as `1.2.3`. | the latest release | yes |
| `PCO_REPO` | `install.sh` | The GitHub repository the release comes from, as `owner/name`. | `anaryk/proxmox-cloudflared-operator` | a fork only |
| `PCO_SKIP_SETUP` | `install.sh` | `1` stops before the hand-over to `pco setup` (host: after the package is installed) or to `pco appliance install` (appliance: after the checks, with nothing installed). The script prints how to go on: itself again, with the variables that made the run what it was, without this one, and with its arguments. | unset | yes |
| `PCO_DEB`, `PCO_CHECKSUMS`, `PCO_SIGNATURE` | `install.sh` | Local files to install from, so that the package, `checksums.txt` and its signature are not downloaded. `PCO_DEB` and `PCO_CHECKSUMS` are set together, and `PCO_SIGNATURE` too unless the signature check is skipped. The signature is checked as always. The appliance profile still has Proxmox download the template, from the release the installer was built for, unless `PCO_TEMPLATE` gives it as a file; a node without internet needs that. | unset | yes, for a node without internet |
| `PCO_INSECURE_SKIP_SIGNATURE` | `install.sh` | `1` trusts the checksum alone, without the signature of `checksums.txt`. | unset | no |
| `PCO_TEMPLATE` | `install.sh`, appliance profile | The appliance template as a local file. It is checked against the signed `checksums.txt` and passed to the installer as `--template`; it is for a node that cannot download it. The host profile refuses it with an error, and so do `--uninstall` and the other [commands on the node](appliance.md#commands-on-the-node). | unset: Proxmox downloads it | yes, for a node without internet |
| `PCO_RESUME` | `install.sh`, appliance profile | The journal of an appliance install that did not finish, as the script names it when the installer fails. The installer finishes the run or takes it back. The package is still downloaded, as the node has no pco to run it with. The script prints the variables to run it again with, `PCO_PROFILE=appliance` among them; the host profile refuses `PCO_RESUME` with an error, and so do `--uninstall` and the other [commands on the node](appliance.md#commands-on-the-node). | unset | yes |
| `PCO_WEB_LISTEN` | `pco web`; the daemon, from `/etc/default/pco-web` | The address the web interface listens on, `host:port`. `--listen` wins over it. The daemon reads it from the file, and not from the environment of `pco web`, to tell which names and addresses the certificate it renews must hold; a value set in a drop-in of `pco-web.service` instead is seen by `pco web` and not by the renewal. | `127.0.0.1:8643`; `pco setup` writes the address of the node and port 8643 into `/etc/default/pco-web` | yes |
| `PCO_WEB_HOSTS` | `pco web`, `pco setup`; the daemon, from `/etc/default/pco-web` | More host names, or addresses, the web interface is reached by, separated by commas. It answers to its Host header only for the names of the node, the listen address and these, and `pco setup` and the daemon's renewal put them into the certificate they make. `--hosts` wins over it. As for `PCO_WEB_LISTEN`, the daemon reads it from the file only. | unset | yes |
| `PCO_WEB_HSTS` | `pco web` | `1` sends `Strict-Transport-Security`, which a browser then holds for every port of the host name; `0` or unset does not. Any other value stops `pco web` with an error. | off | yes, with care: a browser then uses HTTPS only, on every port of the host name |
| `PCO_WEB_ALLOW_ROOT` | `pco web` | In the appliance, `1` or unset lets `root@pam` sign in with a password, as on the page of Proxmox VE; `0` refuses it. Any other value stops `pco web` with an error. | allowed | `0` where the appliance is reachable from networks root should not sign in from |
| `PCO_WEB_SIGNIN` | `pco web` | The ways to sign in that are on, separated by commas: `ticket`, `password`, `openid`, `oidc`, `token`. Every other way is off and its calls are not there. A way the profile cannot offer stops `pco web` with an error. See [Web interface](web-ui.md#signing-in). | on a node `ticket,token,openid`, in the appliance `password,token,openid`, each with `oidc` once `PCO_WEB_OIDC_ISSUER` is set | yes: `openid,oidc` leaves only the providers |
| `PCO_WEB_READER_PRIVILEGE`, `PCO_WEB_ADMIN_PRIVILEGE` | `pco web` | The privilege on `/` of Proxmox VE that makes a reader, and the one that makes an admin; the two must differ. | `Sys.Audit`, `Sys.Modify` | yes |
| `PCO_WEB_OIDC_ISSUER` | `pco web` | The issuer of pco's own OpenID Connect provider, an `https` URL whose `/.well-known/openid-configuration` pco reads at the first sign-in. Set, it turns the provider on, and the settings below apply. | unset: no provider | yes |
| `PCO_WEB_OIDC_CLIENT_ID` | `pco web` | The id of pco's client at the provider. | none: required with the issuer | yes |
| `PCO_WEB_OIDC_CLIENT_SECRET_FILE` | `pco web` | A file that holds the client secret on one line. The credential `oidc-client-secret` of `pco-web.service` wins over it. Without either, pco is a public client, which PKCE alone protects. `PCO_WEB_OIDC_CLIENT_SECRET` itself is refused: a secret is not read from the environment. | unset | the credential, from a file only root reads |
| `PCO_WEB_OIDC_CLIENT_SECRET` | `pco web` | Never read: set, it stops `pco web` with `PCO_WEB_OIDC_CLIENT_SECRET is not read`, as a secret in the environment can be read by other processes of the user. Put it in a file. | unset | no |
| `PCO_WEB_OIDC_ADMIN_GROUPS`, `PCO_WEB_OIDC_READER_GROUPS` | `pco web` | The groups, separated by commas, whose users are admins, or readers. A user in neither is refused; one of the two lists is required. | none | yes |
| `PCO_WEB_OIDC_GROUPS_CLAIM` | `pco web` | The claim of the ID token that holds the groups, a string or a list of strings. The name is taken whole, so it may hold `/` or `:`, as `https://authgear.com/claims/user/roles`. | `groups` | yes |
| `PCO_WEB_OIDC_USER_CLAIM` | `pco web` | The claim that names the user, as pco shows it and records it with a change, under `@oidc:` and the host of the issuer; the user itself is the issuer and `sub`. | `preferred_username`, then `email` when verified, then `sub` | yes |
| `PCO_WEB_OIDC_EMAIL_DOMAINS` | `pco web` | Email domains, separated by commas: only a user whose `email` is of one of them, and whose `email_verified` is true, may sign in. | unset: any | yes |
| `PCO_WEB_OIDC_SCOPES` | `pco web` | The scopes asked for, separated by spaces or commas; `openid` is required. | `openid profile email` | yes |
| `PCO_WEB_OIDC_REDIRECT_URL` | `pco web` | The callback the provider knows, ending in `/api/session/oidc/callback`. The sign-in must then start under the same name, as the cookie that binds it to the browser is that name's. | `https://<the name the browser used>/api/session/oidc/callback` | when the provider takes one callback only |
| `PCO_WEB_OIDC_LABEL` | `pco web` | What the button on the sign-in page says, at most 40 characters. | `SSO` | yes |
| `PCO_WEB_OIDC_CA_FILE` | `pco web` | A PEM file of a CA that signs the certificate of the provider, trusted beside the system's. The certificate is always checked. | unset: the system's CAs | yes, for a provider with a private CA |
| `PCO_WEB_OIDC_MAX_AGE` | `pco web` | The longest life of a session of the provider, from `5m` to `24h`. The role does not change while it lasts. | `8h` | yes |
| `PCO_CLOUDFLARE_API_URL` | `pco daemon`, `pco setup`, `pco uninstall`, the appliance commands | The base URL of the Cloudflare API, such as `http://127.0.0.1:8787/client/v4`. It must be an `http` or `https` URL of a loopback address or `localhost`, without credentials, query or fragment: it points the commands at a fake Cloudflare on the same machine. | unset: the real API | no: tests, and nothing else is meant to use it. A proxy on the same machine would work, and pco treats it as a test setting all the same: the daemon adds `the Cloudflare API is overridden to <url> (PCO_CLOUDFLARE_API_URL); this is for tests only` to the problems of every cycle, and setup warns. |
| `PCO_TEST_HOOKS` | `pco daemon` | `1` switches on what the test suites drive the daemon with: a cycle holds as it begins for as long as the file `/run/pco/hold-cycle` exists, the way a step that hangs would, so that a suite sees the watchdog restart the daemon. Any other value, and unset, leave the file meaning nothing. | unset | no: tests only. The daemon adds `the test hooks are on (PCO_TEST_HOOKS); this is for tests only` to the problems of every cycle. |
| `PCO_UPGRADE_BASE` | `pco upgrade`; the daemon only reports it | A release host on this machine that takes every download in place of GitHub: an `http` or `https` URL of a loopback address, without credentials, query or fragment. | unset | no: tests only |
| `PCO_UPGRADE_KEYRING` | `pco upgrade`; the daemon only reports it | The absolute path of a keyring a release is checked with instead of the one the package ships, `/usr/share/pco/release-key.gpg`. | unset | no: tests only |
| `PCO_INSTALL` | The daemon, in the env file of a connector | The install a connector belongs to, so that a daemon of another install, as after the store was lost and set up anew, never takes the connector for one of its own. It is not set by hand: the daemon writes it into `/var/lib/pco/tunnels/<tunnel id>.env`, and the connector unit loads that file. | the install id | not a setting |

While `PCO_UPGRADE_BASE` or `PCO_UPGRADE_KEYRING` is set, `pco upgrade` prints a warning first,
and a daemon that has either in its environment adds `the release host or key is overridden
(PCO_UPGRADE_BASE, PCO_UPGRADE_KEYRING); this is for tests only` to the problems of every state.

The installer script, `scripts/install.sh`, takes nothing else from the environment: not
the binary it hands over to, nor the terminal it asks on, nor the directory of the journals,
so that the environment of root cannot change what it runs. The variables of the end-to-end
tests (`PCO_E2E_*`), of the test suites that need a tool (`PCO_REQUIRE_*`) and of the release
process (`PCO_RELEASE_*`, `PCO_APPLIANCE_DIR`) are not part of the product. The
[end-to-end README](https://github.com/anaryk/proxmox-cloudflared-operator/blob/main/test/e2e/README.md)
and [RELEASING](https://github.com/anaryk/proxmox-cloudflared-operator/blob/main/packaging/RELEASING.md)
describe them.

These variables are not pco's, and it reads them too:

| Variable | Read by | Meaning |
|---|---|---|
| `CREDENTIALS_DIRECTORY` | `pco web` | Where systemd puts the credentials of the unit, `tls.crt`, `tls.key` and `pveproxy.crt`. It is set by systemd and not by hand; `--cert`, `--key` and `--pin` name the files instead. |
| `TZ` | `pco web` | The time zone the page shows the node's times in. Without it, the zone `/etc/localtime` links to. |
| `METRICS_ADDR`, `EDGE_IP_VERSION` | The connector unit | Written by pco into `/var/lib/pco/tunnels/<tunnel id>.env`: the loopback address the connector serves its metrics on, and the IP version it reaches the edge with, `auto`. The unit passes them to `cloudflared`. |

## The web interface

`pco-web.service` runs `pco web`, the [web interface](web-ui.md), as the user `pco-web`. `pco
setup` sets it up unless it is given `--no-web`: it writes `/etc/default/pco-web`, makes the
certificate in `/etc/pco/web/`, enables and starts the unit, and prints the address and the
fingerprint of the certificate. `pco setup --repair` puts them back as they should be.

### Its address and names

`/etc/default/pco-web` is the environment of the unit:

    PCO_WEB_LISTEN=192.0.2.10:8643
    PCO_WEB_HOSTS=pco.example.com
    PCO_WEB_HSTS=0

Setup writes `PCO_WEB_LISTEN`, by default the address the cluster status gives for the node and
port 8643, or what `--web-listen` gives, and keeps every other line you wrote. pco web answers to
the short name and the fully qualified name of the node, the address it listens on, and the names
of `PCO_WEB_HOSTS`, each on port 8643 and on the port it listens on; a name under port 443
without the port too. A browser that uses another name is refused, which also stops DNS
rebinding. The rows of [the environment variables](#environment-variables) say what each takes.
After a change, `systemctl restart pco-web`. With the certificate of the cluster CA, the daemon
sees within a minute that the certificate lacks a new name or address, makes a new one and
restarts `pco-web` again.

`PCO_WEB_HSTS=1` adds `Strict-Transport-Security: max-age=31536000` to every answer. Think
before you set it: a browser holds it for the host name, not for the port, and for a year uses
HTTPS for every service of that name, so a service of the node on plain HTTP on another port stops
working in that browser. pveproxy does not send it either. [Troubleshooting](troubleshooting.md#a-browser-that-holds-hsts)
says how a browser forgets it.

The appliance listens on the address of its card `net0` and nowhere else; `PCO_WEB_LISTEN` may
name another port of it. See [Appliance](appliance.md#the-web-interface).

### How users sign in

`PCO_WEB_SIGNIN`, the privileges of the roles and pco's own OpenID Connect provider are lines of
the same file. A provider that signs everyone in, and nothing else:

    PCO_WEB_SIGNIN=oidc
    PCO_WEB_OIDC_ISSUER=https://id.example.com
    PCO_WEB_OIDC_CLIENT_ID=pco
    PCO_WEB_OIDC_ADMIN_GROUPS=pco-admins
    PCO_WEB_OIDC_READER_GROUPS=pco-readers

with the client secret in `/etc/pco/web/oidc-client-secret`, mode `0600`, and a drop-in of the
unit that hands it over, made with `systemctl edit pco-web`:

    [Service]
    LoadCredential=oidc-client-secret:/etc/pco/web/oidc-client-secret

A wrong line stops `pco web` at its start, with the setting in the error, and `systemctl status
pco-web` shows it. [Web interface](web-ui.md#through-an-openid-connect-provider) says what each
way does.

### The firewall

When the firewall of Proxmox VE is on, browsers need TCP port 8643 to the node, which setup says
with the rule it would add:

    pvesh create /nodes/node1/firewall/rules --type in --action ACCEPT --proto tcp --dport 8643 --enable 1

Add `--source` with the network of your admins, so that nobody else reaches the sign-in page.

### Its certificate

    pco web cert

prints the mode, the names the certificate is for, until when it is valid, and its SHA-256
fingerprint, which a browser shows to compare ([the command](cli/pco-web-cert.md)). The three modes, which `pco setup --web-cert`
chooses, are in [Security](security.md#the-certificate):

- `ca`: the daemon makes a new key and certificate 30 days before the end, and at once when the
  certificate lacks a name or address the node has now, writes them, and restarts `pco-web`, with
  an event of the kind `web`. [`pco web cert renew`](cli/pco-web-cert-renew.md) does it now.
- `own`: [`pco web cert import <crt> <key>`](cli/pco-web-cert-import.md) checks your pair and puts it in place, and restarts
  `pco-web`. pco does not renew it; `pco doctor` warns in its check `web certificate` 30 days
  before it ends. `pco setup --repair --web-cert ca` goes back to a certificate pco renews.
- `pveproxy`: links to the pair pveproxy serves; the daemon follows them when pveproxy's changes,
  as after a renewal of its ACME certificate, and restarts `pco-web`.

pco web checks every sign-in with pveproxy on the node, and only when pveproxy presents the
certificate it served when `pco-web` started, which `/etc/pco/web/pveproxy.crt` links to. The
daemon looks every minute at what pveproxy serves, and when that changed it points the link at the
new certificate and restarts `pco-web`: until then, up to a minute, sign-ins fail with `Proxmox VE
on this node does not answer, or presents another certificate than the node's`.

### Its log

    journalctl -u pco-web

has every sign-in, sign-out and refused sign-in, with the user, the method and the client's
address, every request that failed, and every call the daemon refused, with its method, path and
status. Never a ticket, a token, a password, a query or a body. More comes with a drop-in from
`systemctl edit pco-web`:

    [Service]
    ExecStart=
    ExecStart=/usr/bin/pco web --log-level debug

What an admin does through the page is an event of the daemon too, of the kind `admin`, with the
actor, as `alice@pve (ticket)`: `pco events` shows it beside what root did on the command line,
`root (cli)`.

### Without it

`pco setup --no-web` leaves it out, and `systemctl disable --now pco-web` stops it on a node that
has it. The daemon answers the user `pco-web` on its socket only while
`/usr/lib/systemd/system/pco-web.service` exists, and decides that when it starts.

## Upgrades

This is the host profile; the appliance upgrades with `pco upgrade`, as
[Upgrades in the appliance](#upgrades-in-the-appliance) says.

To upgrade, install the new package, with the installer or with `apt install` of the new
`.deb`; see [Quickstart](quickstart.md). On an upgrade the package reloads systemd and
restarts `pco.service` and `pco-web.service` if they were running. The connectors are not touched, because
restarting them would drop the tunnels they serve; they run on with the binary they started
with, and the files of a connector are rewritten and the connector is restarted only when
the daemon finds them different from what it wants. A change that cloudflared does not read
is no reason to restart it: the env file of a connector from an earlier version, which lacks
the name of the install, is rewritten and the connector runs on.

From this release on, a guest's route for the apex of a zone or for a wildcard is published
only when an `allowHosts` pattern names it (see [Settings](settings.md#hostname-patterns)), and a guest whose
Notes name more than `maxHostnamesPerGuest` hostnames, 32 by default, publishes none. Such
routes stop at the first cycle after the upgrade: they are `rejected`, their hostnames are no
longer in the tunnel's configuration, and the records pco made for them are kept and left
alone, so that they serve again once a pattern names them. Add the patterns before you
upgrade if those names are to go on.

`pco setup` can be run again after an upgrade: it changes nothing that is in order and notes
the new version in the node registry.

On a cluster, upgrade one node at a time, the nodes that are not the controller first, and hand
the lease off before you upgrade the controller's node (`pco cluster handoff`). A node may run the
release before or after the controller's while the others are upgraded, and `pco cluster status`
and `pco doctor` show which run what. The restart of the package gives the lease back on a node
that holds it, so its next start draws a new epoch, one sentinel rewrite per tunnel; a node that
stands alone keeps its epoch. The first start of this release on an install an earlier release
made writes the objects of a cluster beside the old ones and leaves those as they were, so that
the earlier release can be installed again on any node and serves the same routes, until
[`pco cluster finish-upgrade`](cli/pco-cluster-finish-upgrade.md) ends the upgrade once every node
runs the new one. Until then the settings the new release adds cannot be set, and
`pco doctor` warns `upgrade`. [Upgrade and go back](guides/upgrade-and-rollback.md) has the
steps. `pco setup --repair` re-asserts the role, user, token
and tags in Proxmox, as after a restore of the node or an upgrade of Proxmox VE that changes
privileges.

The package does not touch the egress table either. When a release changes the filter, the
table in place is not the one the new daemon loads: `pco egress show` and `pco status` say so
until the daemon's next check loads the new one, and `pco egress load` does it by hand.
Downgrades are not supported: see [the rule for compatibility](settings.md#compatibility). The
one exception is the release before this one, which can be installed again until the upgrade is
finished, as above.

`cloudflared` comes from Cloudflare's apt repository, and `apt upgrade` updates it. A
running connector keeps the binary it started with until it restarts. To use the new one,
restart the connectors, one at a time. A connector that stops gives its open requests up to
30 seconds to finish (`--grace-period 30s`, and the unit allows 45 seconds to stop), and the
routes of its tunnel are unreachable for a short moment while it reconnects:

    systemctl restart pco-cloudflared@<tunnel id>

`pco doctor` warns when `cloudflared` is more than ten months old.

## A cluster

On a cluster pco runs on every node. Install the package and run `pco setup` on each: the first
node makes the install, and each further node joins it, with its key and certificates from the
install's CA and an entry of the node registry as `joining`, which the controller admits once
its agent reported ([Add a node](guides/add-a-node.md)). Every node runs the daemon and its
agent, and the node that holds [the lease](#the-lease) is the controller.
[Architecture](architecture.md#pco-on-a-cluster) describes the roles, the agent channel and how
the routes are placed, and [Run pco on a cluster](guides/clusters.md) is the guide. The
appliance is one for a cluster in its own way; see
[the appliance on a cluster](#the-appliance-on-a-cluster).

Before the first further node joins:

- **Clocks in step.** The cluster filesystem judges whether the lock of the lease expired by the
  wall clock of the node with the lowest node id, and a controller that loses the lease must
  stop writing well before another node can take it. Run chrony, as Proxmox VE asks anyway, on
  every node, and never step a node's clock by hand, that node's above all. A step there can
  move the lease away from a controller that is alive: no two controllers write, but the
  install loses a tenure. `pco doctor` warns when a node's clock is more than 2 seconds off the
  controller's and fails at 10.
- **Every node on the same release.** Every node runs the same release of pco before a further
  node joins.
- **The agent channel.** The controller listens on TCP port 8644 of its agent address, which
  `cluster.agentNetwork` chooses, by default the address the node's name resolves to. With the
  firewall of Proxmox VE on, `pco setup` offers the datacenter rule
  `IN ACCEPT -p tcp -dport 8644 -source +pco-nodes` and keeps the agent address of every node in
  the ipset `pco-nodes`. A channel that does not get through leaves the nodes `unknown`, while
  corosync, on another network, sees them fine.
- **A quorum device on two nodes.** A cluster of two loses its quorum with either node, and
  nothing is written while it has none, so without a quorum device no controller takes over
  when one node is lost. The connectors of the other node serve on all the same.
  `pco doctor` warns about a cluster of two without one, and fails on the quorum overrides of
  corosync that let two parts of a cluster both be quorate.

### Where to run a command

The controller answers every command, and the web interface is served by it alone. On any other
node, a command that changes the install, or reads what only the controller knows, is refused
before anything is done, with the node to run it on:

    pco: this node is not the controller; run it on node1 (10.0.0.1)

or, while no node holds the lease, `no controller is reachable (lease held by node1 since
<time>)`. Every node answers what it knows itself: `pco status`, `pco agent status`, `pco doctor`
with its own checks, `pco events --kind security`, and the local block of
[`pco egress block`](cli/pco-egress-block.md), which works without a controller. The commands
that work on the node directly, `pco setup`, `pco uninstall`, `pco netns status`, work on any
node. pco web on another node redirects a page to the controller's web interface; sign in again
there, as the ticket of Proxmox VE is bound to the host name it was given for.

### Reading the nodes

`pco status` on any node of a cluster has two more lines: which node is the controller, and how
the agent of this node fares. On a node that is not the controller:

    Controller:  node1 (10.0.0.1), generation 3
    Agent:       hears the controller, heartbeat 4s old; snapshot 42 of generation 3, 7s old; 2 connectors, 5 egress targets

The agent says `in the controller's process` on the controller's node, `the controller is
silent for <time>` after a minute without an answer, and `stood down: <why>` on a node that was
removed. [`pco agent status`](cli/pco-agent-status.md) has the agent in full, with the
fingerprint of its certificate:

    Node:        node2
    Kind:        host
    Controller:  node1
    Epoch:       3.f00d
    Desired:     seq 42, 7s old
    Connectors:  2
    Egress set:  5 targets
    Certificate: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08, ends 2026-12-20T14:00:00+02:00
    Replicas:    ready 6f1d0c2e: 3, aaaa0c2e: 1 (heartbeat 4s old)

On the controller, [`pco cluster status`](cli/pco-cluster-status.md) shows the cluster as its
last cycle found it, and [`pco node list`](cli/pco-node-list.md) the registry:

    Controller:  node1
    Generation:  3
    Lease:       held by node1, valid, refreshed 4s ago
    Quorum:      quorate, 3 members
    Coverage:    every node watches its forwarding tables

    Nodes:
      NAME   STATE   ROLE        KIND  AGENT                   REPLICA  TARGETS                   PINNED  CERT ENDS
      node1  active  controller  host  heard 1s ago, watching  ready    3 ok, 0 failing, 0 below  0       2026-11-30T14:00:00+02:00
      node2  active  agent       host  heard 3s ago, watching  ready    3 ok, 0 failing, 0 below  1       2026-11-30T14:00:00+02:00
      node3  active  agent       host  heard 2s ago, watching  ready    3 ok, 0 failing, 0 below  0       2026-11-30T14:00:00+02:00

`Coverage` says whether every node's forwarding-table watch runs, which the proofs of guests on
other nodes need, and names the nodes whose watch does not. `Upgrade`, `Rotation` and `Blocks`
appear when an upgrade is not finished, the secrets of a forgotten node are being rotated, or
addresses are blocked on every node. `Held` appears while the cycles of the controller hold
before they hear the agents, as while a lost node keeps the inventory from being read whole:
the controller and the quorum are current, the coverage and the blocks are as judged at the
time it names. A controller whose own lease is no longer valid says `its lease expired`. Both
commands exit 1
when a node is `unknown`, `down` or `contested`. `pco doctor --cluster` on the controller adds the
checks of every active node to its own ([Problems](problems.md#checks-of-a-cluster)).

### The cycle on a cluster

The controller runs [the cycle](#the-cycle-in-plain-words) for the whole install, with the
nodes in it:

1. It reads the registry and `/etc/pve/.members` too, and gives each node its state: a node
   whose agent sent no status for 30 seconds is `unknown`, one the cluster lists offline
   `down`, and a node that joined is admitted once its agent reported every shared route.
2. The guests are those of the whole cluster, from the API, as on a node alone.
3. The address of a guest's route is chosen and proven by the agent of the node that runs the
   guest, and every other replica verifies it; the controller takes what each agent reported
   for its snapshot, and waits a few seconds for the reports of this cycle before it goes on
   with the latest.
4. It decides where each route is served, in the shared tunnel or one pinned to a node, and
   plans each tunnel's rules from that.
5. It sends each agent its desired state, and writes a rule for a target only once every node
   of the tunnel reported it in its egress filter; a target leaves a node's filter only after a
   configuration without its rule was written.

The agents run their connectors, filters and gateways from what they were sent, beside the
cycle, and keep doing so while no controller answers. What the controller writes to Proxmox, a
card on the managed network of a guest of another node, it sends to the agent of that node,
which runs `qm set` or `pct set` itself and only under the epoch that sent it.

### What a node's loss costs

| What is lost | What goes on | What stops, and until when |
|---|---|---|
| A node that is not the controller | The shared routes, through the replicas of the other nodes: Cloudflare stops sending requests to the lost connector once it sees it gone. Everything the controller decides. | The routes pinned to that node, whose guests ran there, until the guests run on another node, as high availability of Proxmox restarts them; the controller then moves their routes to the new node's pinned tunnel. |
| The controller's node | Every connector of the other nodes, from the last desired state of each. | Every change: new routes, withdrawals at Cloudflare, records, cards, rotations. A takeover gives a node the lease about two and a half minutes after the loss; see [the lease](#the-lease). |
| The controller's daemon, by a crash | Everything: the connectors run on. | Changes, for the few seconds systemd takes to start it again. It keeps the lease and the epoch. |
| The agent channel, while corosync works | Every connector, from the last desired state. | The controller sees the nodes `unknown` and holds their placements; no node takes over, as the lock is alive. `pco doctor` on the controller names the nodes. |
| The quorum | Every connector. | Every write, to the store, Cloudflare and Proxmox, within five seconds, until the quorum is back. |

A clean reboot of the controller's node, and [`pco cluster handoff`](cli/pco-cluster-handoff.md)
before it, hand the lease to another node within seconds: it is the way to take the
controller's node down for maintenance. [Controller failover](guides/controller-failover.md)
has what an admin sees.

### Events, settings and the nodes

- **Events.** The agents send their events with their status, and `pco events` on the
  controller shows them with their node. The kinds of a cluster are `node`, `lease`, `enrol`,
  `placement`, `attestation`, `block`, `rotation` and `audit`;
  [Problems](problems.md#event-kinds) has each. The security events, from the lease, the
  enrolments, admissions, forgets, rotations and blocks to what admins did, are written by the
  node that acted to its journal and to its own file in the cluster root, so that
  `pco events --kind security` shows them on any node, also when the node that held the lease is
  lost.
- **Settings.** The keys of `cluster` say where the agents listen, which nodes run the shared
  tunnel, whether Proxmox's maintenance mode drains a node, whether forgetting a node rotates the
  shared tunnel's secret, and how many routes may move to admit a node;
  [Settings](settings.md#cluster) has them.
- **The nodes.** [`pco node drain`](cli/pco-node-drain.md) takes a node out of the shared
  tunnel for its maintenance and [`pco node undrain`](cli/pco-node-undrain.md) takes it back;
  Proxmox's maintenance mode does both by itself while `cluster.followMaintenance` is on.
  [`pco node set --controller-eligible=false`](cli/pco-node-set.md) keeps a node from ever being
  the controller. [`pco node forget`](cli/pco-node-forget.md) removes a node that is gone, and
  [Remove a node](guides/remove-a-node.md) has the steps.

## The lease

On the host one node writes: the one that holds the lease, a lock directory in the cluster
filesystem, `/etc/pve/priv/lock/pco-leader`, taken and kept the way the HA manager of Proxmox
keeps its own. A node that stands alone holds it too, as the cluster filesystem runs in local
mode there. The daemon refreshes the lock every 10 seconds and writes only while its last
refresh is at most a few seconds old, the cluster is quorate by `/etc/pve/.members`, read every
two seconds, and nothing stood still in between; `pco status --json` shows the lease under
`lease`.

Each time a node takes the lease anew it draws a new epoch, one generation higher, which it
writes into `leader.json` and the sentinel of every tunnel. That happens once after an
upgrade to this release. A node that stands alone, with no cluster in `/etc/pve/.members` and
no other node registered, has nobody to give the lease to: a clean stop or restart of the
daemon keeps the lock, and the next start of the same boot keeps the epoch; after a reboot or
a power loss it takes its own lock at once and draws one new epoch for the new boot, as it
does for a lock that `leader.json` gives to no node, as after `pco setup --recover`. `pco
uninstall` removes the lock such a node kept, so that a later setup does not wait two minutes
for it to expire. A node of a cluster gives the lease back on a clean stop, so that another
node takes it within seconds,
and its next start takes it with a new generation; a daemon that ended without giving it back,
as after `kill -9` or a restart by the watchdog, finds the lock of its node and boot still its
own and keeps the epoch, and after a crash or a power loss of the node the lock expires two
minutes after its last refresh, and a node takes it then. In tests another node took the lease
123 to 127 seconds after the last refresh of a node that lost its power, and within four seconds
of a clean stop. A node whose agent still hears a controller with a valid lease never tries to
take it, whatever its own clock says, and a node that `pco node set --controller-eligible=false`
marked, or that is draining, removed or contested, never does. The expiry is judged by the wall
clock of the node with the lowest node id, which is why [the clocks must be in step](#a-cluster).

A controller writes nothing, and says why, while the store is older than what the agents
remember, went back under it, or was made in another cluster: after a restore of
`/etc/pve/pco`, or a copy of a node's disk. [`pco promote`](cli/pco-promote.md) shows what
differs and, confirmed, draws a new epoch above every sentinel of the install at Cloudflare
and every epoch an agent reported, and sets observe-only mode until `pco apply`. It refuses when
nothing differs and nothing holds the daemon, as a new epoch rewrites the sentinel of every
tunnel (`--force` does it all the same), and for a store of another cluster it wants the name
of that cluster, or its fingerprint, typed or given with `--cluster`. Once confirmed it reads everything
again, and draws nothing when what differs is not what it showed. Nothing pco does makes a
store go back: `pco setup` run again only adds and updates objects, and `pco uninstall` stops
the daemon before it removes any.

A controller learns that the store is older than what the agents remember from the agents
themselves, so a new controller on a cluster writes nothing, to the store or at Cloudflare,
until the agent of every node that is neither down nor removed has reported to it once
(`waiting for the agents of <nodes> to report to this controller ...`). It waits for a minute
at most: a node whose agent cannot reach it, as when the agent channel is cut while corosync
works, would otherwise keep the whole cluster from a controller. That minute bounds the
defence against a restored store: if the one agent that remembers a later epoch is also the
one that cannot report, the controller writes after the minute, and stops as soon as that agent
reports. The silent nodes are `unknown`, nothing is withdrawn for them, and the controller
names them (`.members lists <n> nodes online that have sent no status (<nodes>) ...`). After a
restore, check that every node's agent reports before you trust the first writes. Service
addresses and managed cards wait longer: an admitted node that has never reported to the new
controller holds every new one until it reports or you `pco node forget` it, since what its
gateway maps is not known.

The engine has a deadline of 75 seconds per cycle, and pings the watchdog of systemd every 15
seconds only while a cycle runs that began less than 75 seconds ago, or while it waits for the
next one. The reads before a cycle, the first checks of new credentials and of the access
control, have deadlines of their own and count as part of it. A daemon whose engine hangs is
restarted 90 seconds after its last ping: between 90 and 165 seconds after the cycle that hung
began, and it keeps its epoch. An agent container has no engine; the loop of its agent, which
proves the container every 30 seconds, pings the watchdog by the same rules, with a deadline of
50 seconds on the checks of each step and 15 more for the stop of the connectors when the checks
go against the container: a slow Proxmox API cuts the checks short and keeps the last verdict,
and a check that hangs restarts the daemon the same way. The
Cloudflare credentials are read into memory only while the node holds a valid lease, and
dropped when it loses it or is fenced.

## The appliance

What this page says holds in the [appliance](appliance.md) too, inside its container. This
section is what differs. Run the commands in the appliance, or from the node with
`pct exec <vmid> --` in front.

### Its units

The appliance runs the units of the package, enabled by its template, and drop-ins in
`/etc/systemd/system` that bind them to the appliance:

| Unit | In the appliance |
|---|---|
| `pco-net.service` | Runs `pco net load` before the network and before the other units of pco, after `systemd-sysctl.service`: it puts in place the dummy device `pco0`, the route of the service prefix `198.18.0.0/16` to it and the table `inet pco_net`, which rejects anything sent to the prefix that has no mapping. The daemon keeps them in place, as it does the egress table. |
| `pco-egress.service` | As on a host. |
| `pco.service` | Requires `pco-net.service` and starts after it. It exits with status 78 when `/var/lib/pco` is not a volume of its own with the marker of pco, and `RestartPreventExitStatus=78` keeps it failed instead of starting again every 5 seconds. `OOMScoreAdjust=500` makes the kernel end it before a connector under memory pressure: in the container's user namespace a connector cannot lower its own score. |
| `pco-cloudflared@<tunnel id>.service` | Requires `pco-net.service` as well, and starts only while `/run/pco-appliance/identity-ok` exists: the identity flag, on a tmpfs, which the daemon writes once it has proven in this boot that the container is the appliance, and removes on a copy and while a principal other than an admin can reach into it. A start without the flag is skipped, not failed, and the daemon starts the connectors at its next cycle. |
| `pco-web.service` | Starts after `pco.service`, which makes its certificate, and signs users in at the node's API as the daemon reaches it. |
| `pco-first-boot.service` | Installs the security updates of Debian published since the template was built, at every start until it has once succeeded. |
| `unattended-upgrades.service` | Installs the security updates of Debian every day, and nothing else. |

`nftables.service` is masked in the appliance: its configuration flushes the whole ruleset, and
with it both tables of pco. `pco doctor` fails its `nftables` check when the unit is enabled,
and warns in any other state but masked. `pco-netns.service` is masked too: it brings up the
gateway namespace of the host profile, and the appliance has none, as its legs are network
cards of the container, `net1` to `net9`, which `pco-net.service` restores at boot from the
same cache and the daemon adds through the API ([Networking](networking.md#the-cards-of-the-appliance)).
An upgrade of the package masks it in an appliance made from an older
template, and clears a failure it left, so that the container is no longer degraded by it.

After a start of the container no connector runs until the daemon's cycles have proven the
container and read the access control of Proxmox, and no connector reaches a guest before the
egress filter has its targets. A published hostname answers 1033 while no connector is
connected, then 502, for those first cycles.

### Its state

The store has the same files as on a host, under three roots on the state volume, `mp0`
mounted at `/var/lib/pco`: `cluster/` for what a host keeps in `/etc/pve/pco`, `private/` for
`/etc/pve/priv/pco`, and `/var/lib/pco` itself for the state of the node. Every write is flushed
to disk, the directory too, before the daemon goes on. The installer puts the marker
`/var/lib/pco/.volume` on the volume, and the daemon refuses to start without it, so that a
restore that brought an empty volume, or none, makes it stop and say so instead of writing
secrets onto the root filesystem. [Files](files.md#the-appliance) lists the paths.

### Upgrades in the appliance

pco and `cloudflared` are held, and `pco upgrade` upgrades them in place; apt does not.
[Appliance](appliance.md#upgrades) has the details, and
[the upgrade guide](guides/appliance-upgrade.md) the steps. Before an upgrade take a snapshot of
the container on the node, named `pco-pre-upgrade-<YYYYMMDD>`, which `pco doctor` accepts for 7
days; after a rollback to it, `pco appliance recover` follows when the daemon says that its state
is older than its last write at Cloudflare. Debian's security updates install themselves, as
the units above say; the templates of the monthly releases carry them for new installs.

### Backups

Back the appliance up with `vzdump` in snapshot mode, on a storage that can snapshot. The state
volume is left out, and a restore is followed by `pco appliance repair --recover`; see
[Appliance](appliance.md#snapshots-backups-and-their-limits), which has what each mode costs
the connectors: in two runs, gaps of at most 0.38 seconds in snapshot mode, about 3 seconds in
suspend mode, and the whole backup, about 29 seconds, in stop mode.

### The appliance on a cluster

A combined appliance serves a cluster from one node, and reaches the guests on its segments,
whichever node they run on, all at `observed`; a controller container with an agent container on
each other node serves every node from that node, as [Appliance](appliance.md#a-cluster-of-appliances)
describes. The installer says which cluster the node is a
member of, and warns when it finds another appliance. As a host does, the appliance writes
nothing while its cluster has no quorum: it reads `/cluster/status` in every cycle and holds
while the cluster is not quorate, with the problem line
`the cluster is not quorate; nothing is written`. A node that is in no cluster counts as
quorate. When the node of a combined appliance is down, so is every hostname it serves.

The appliance never publishes an address of a node. It learns them from `/cluster/status` and
from the addresses each node is configured with in `/nodes/<node>/network`, and keeps every one
it has seen. An address a node holds only at run time, as one from DHCP on a bridge or one added
with `ip addr`, is in neither: the installer and `pco appliance repair` add the global IPv4
addresses of the node they run on. Give the nodes static addresses, or run a repair on a node
after its address changed.

## For packagers

The binary is built with the Go build tag `nomsgpack`, which the Makefile, the lint
configuration, the release configuration and the tests all pass. Without it the HTTP library
links a msgpack codec the daemon's API never uses, about 6 MB of binary. A build without it
works.
