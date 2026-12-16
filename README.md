<picture>
  <source media="(prefers-color-scheme: dark)" srcset="web/src/brand/logo-dark.svg">
  <img alt="pco" src="web/src/brand/logo-light.svg" width="176" height="64">
</picture>

# pco

[![ci](https://github.com/anaryk/proxmox-cloudflared-operator/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/anaryk/proxmox-cloudflared-operator/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/anaryk/proxmox-cloudflared-operator)](https://github.com/anaryk/proxmox-cloudflared-operator/releases)
[![licence](https://img.shields.io/github/license/anaryk/proxmox-cloudflared-operator)](LICENSE)
[![Go Report Card](https://goreportcard.com/badge/github.com/anaryk/proxmox-cloudflared-operator)](https://goreportcard.com/report/github.com/anaryk/proxmox-cloudflared-operator)
[![docs](https://img.shields.io/badge/docs-anaryk.github.io-0f766e)](https://anaryk.github.io/proxmox-cloudflared-operator/)


pco is a Cloudflare Tunnel operator for Proxmox VE. Tag a guest, list the
hostnames it should serve in its Notes, and pco publishes them through a
Cloudflare Tunnel.

## Quick start

On a Proxmox VE node, as root:

1. Install and set up: `curl -fsSL https://raw.githubusercontent.com/anaryk/proxmox-cloudflared-operator/main/scripts/install.sh | bash`
   asks for a [Cloudflare token](docs/cloudflare-token.md) and starts in observe-only mode.
2. Tag a guest `cf-tunnel` and write `app.example.com -> :3000` in a `cf-tunnel` block of its Notes.
3. `pco plan` shows what would change, `pco apply` publishes it, `pco status` shows the routes.

The web interface is on port 8643 of the node. Sign in with your Proxmox VE session, an API token, an
openid realm of Proxmox VE or an OpenID Connect provider of your own ([Web interface](docs/web-ui.md#signing-in)).
[Settings](docs/settings.md) and the environment of the web interface in [Operations](docs/operations.md)
are the configuration; the [FAQ](docs/faq.md) answers the usual questions.

## What it is

pco runs as a daemon on a Proxmox VE node. It reads the guests through the
Proxmox API, takes the ones that carry the tag `cf-tunnel`, and reads hostnames
and ports from their Notes. It then keeps Cloudflare in line with what it found:
a tunnel for each Cloudflare account, the ingress rules of the tunnel, and a
proxied DNS record for each hostname. A `cloudflared` connector for each tunnel
runs on the node as a confined systemd unit. Before pco publishes an address it
checks that the guest really answers for it, so that a guest cannot publish the
address of the node or of another machine by naming it in its Notes.

## What it is not

pco is not a reverse proxy and is never in the data path: traffic goes from
Cloudflare to the connector on the node to the guest, and does not pass through the
daemon. It does not create guests, never writes their tags or Notes, and changes a guest
in one way only, with its consent: a network card on pco's managed network.
It publishes HTTP and HTTPS to IPv4 origins and nothing else: no TCP or SSH
tunnels, no WARP or private networks, and no Cloudflare Access policies. A
published hostname is public, and what protects the application behind it is the
application.

## What it does

- Publishes the hostnames that the Notes of tagged virtual machines and containers list,
  over HTTP or HTTPS to a port of the guest.
- Proves that an address belongs to the guest with ARP and the forwarding table of the
  bridge, and goes on watching: an address whose MAC moves is cut off at once.
- Confines each connector with an nftables filter to Cloudflare, the resolvers of the node
  and the verified addresses.
- Reaches the guests the node is not on: a network the node has no address in is attached
  with a leg of pco's own, in a namespace that answers nothing of the node, and the guests
  there are served through it untouched; or the guests that consent get a card on pco's own
  managed network, with an address pco gives, DHCP pco serves and an isolation pco proves
  (see [Networking](docs/networking.md)).
- Writes the tunnel configuration and a proxied CNAME for each hostname, changes only the
  records that carry its marker, and removes a record once its hostname has been unwanted
  for a grace period.
- Starts in observe-only mode: `pco plan` shows what would change, and nothing changes at
  Cloudflare until `pco apply`.
- Keeps hostnames apart: the first guest to claim one keeps it, an apex or a wildcard is
  published only when a setting names it, and an admission mode has an admin approve each
  guest.
- Says what it does and why, with `pco status`, `pco routes`, `pco diagnose <hostname>` and
  `pco doctor`.
- Has a web interface on the node, where a Proxmox user signs in with their own login, the
  session of Proxmox VE, a password, an API token or any OpenID Connect realm of Proxmox VE, or
  through an OpenID Connect provider of its own: readers look at the routes, tunnels and
  traffic, and admins act on them.
- Installs on the node, or as an appliance, a container that holds pco and its connectors
  and leaves the node itself without them (see [Profiles](docs/profiles.md)).
- Runs on every node of a cluster: each node serves its own connectors, and one node, the
  controller, decides and writes for all; when its node is lost, another takes over (see
  [Run pco on a cluster](docs/guides/clusters.md)).

![The overview of the web interface: the routes by state, the edge traffic of the last 15 minutes, the connectors, what needs an admin, and the flow map from the hostnames to the guests](docs/images/ui-overview-light.png)

[Architecture](docs/architecture.md) has the parts, the cycle and the path of a request,
with diagrams, and [Web interface](docs/web-ui.md) every page of the interface.

## What it needs

To run pco on a node, the host profile:

- Proxmox VE 8.4 or a later 8.x, which is on Debian 12, or Proxmox VE 9.x, which is on
  Debian 13, on amd64 or arm64. `pco setup` refuses any other version.
- Root on the node, to install the package and run `pco setup`.
- `cloudflared`, which runs the tunnels. `pco setup` installs it from Cloudflare's package
  repository when it is missing, and asks first; the package of pco only recommends it.
- A Cloudflare account with a domain whose zone is active, and an API token with Cloudflare
  Tunnel Edit on the account and Zone Read and DNS Edit on the zone (see
  [Cloudflare token](docs/cloudflare-token.md)).
- Outbound access from the node: port 7844, TCP and UDP, to Cloudflare's edge for the
  connectors, and port 443 for the API.
- Guests with an IPv4 address that pco can learn, on a bridge where the node has an IPv4
  address too, or that pco reaches through a leg of its own (see the
  [Quickstart](docs/quickstart.md) for the whole list).

The appliance installs nothing on the node and carries its own `cloudflared`; see
[Profiles](docs/profiles.md). The packages, their checksums and the signature of the
checksum file are on the [releases page][releases].

## Status

pco is 0.x: the releases on the [releases page][releases] are signed and installable, and a
minor release may still change a setting or a command; [CHANGELOG.md](CHANGELOG.md) says what
changed and how to move. The host profile, the appliance profile and the web interface are in
every release.

pco runs on a node alone or on every node of a cluster. On a cluster the node that holds a
lease on the cluster filesystem is the controller, the one that writes, and every node runs a
replica of the tunnel, so a hostname keeps answering when a node is lost; another node takes
over the controller's work about two and a half minutes after its node is lost, and within
seconds of a clean hand-off. The appliance has the same roles in containers, with the
controller as a Proxmox HA resource if you choose.

## Install

The installer downloads the package of the latest release, checks the signature of the
checksum file and the checksum of the package, installs it, and starts the setup:

    curl -fsSL https://raw.githubusercontent.com/anaryk/proxmox-cloudflared-operator/main/scripts/install.sh | bash

That installs the host profile, pco on the node itself, which is the default. On a
terminal the script first asks, and Enter keeps it.

The other choice is the appliance: pco and its connectors in an unprivileged container,
with nothing installed on the node. Choose it explicitly with `--appliance`; the other
arguments go to the installer of the appliance, which needs the storage when the node has
more than one for containers:

    curl -fsSL https://raw.githubusercontent.com/anaryk/proxmox-cloudflared-operator/main/scripts/install.sh | bash -s -- --appliance --storage local-zfs

[Appliance](docs/appliance.md) says what it creates, what it asks and what it proves less
than the host profile, and [Profiles](docs/profiles.md) sets the two side by side.

Run it as root on the node. The release key the script carries has the fingerprint
`3D326CB52862A2E91C9919EFA98A1ED57B31F91B`, and it prints which key the signature was
made with. [SECURITY.md](SECURITY.md#verifying-a-release) says how to check that key
before the script runs, and how to verify a release by hand and install the package with
`apt install ./pco_<version>_<arch>.deb`. To run a checkout, `make snapshot` builds the
packages; it needs Go and network access, so build on another machine and copy the `.deb` to
the node. Then run `pco setup`.
[Quickstart](docs/quickstart.md) walks through all of it.

## A minimal example

Add the tag `cf-tunnel` to a guest, and write this in its Notes:

~~~text
```cf-tunnel
app.example.com -> :3000
```
~~~

Then, on a node where pco is set up:

    pco plan      # what pco would change
    pco apply     # start publishing
    pco status    # the routes, tunnels and connectors

`app.example.com` now goes through the tunnel to port 3000 of the guest. A new install
only observes until `pco apply`.

## Signing in to the web interface

A Proxmox VE user signs in with the session of Proxmox VE in the same browser, or an API token;
an openid realm of the cluster gets a button of its own with no setting in pco. To sign in at
an OpenID Connect provider of pco's own instead, with the role from its groups, add to
`/etc/default/pco-web`:

    PCO_WEB_OIDC_ISSUER=https://id.example.com
    PCO_WEB_OIDC_CLIENT_ID=pco
    PCO_WEB_OIDC_ADMIN_GROUPS=pco-admins
    PCO_WEB_OIDC_READER_GROUPS=pco-readers
    # Only the providers: no password or token on the page.
    PCO_WEB_SIGNIN=openid,oidc

with the client secret handed to the unit as the credential `oidc-client-secret`.
[Web interface](docs/web-ui.md#signing-in) has every way and what it checks.

## Documentation

The pages are published, with search, at
<https://anaryk.github.io/proxmox-cloudflared-operator/>, and the package carries them in
`/usr/share/doc/pco/docs`.

- [Quickstart](docs/quickstart.md): install, set up, publish a first hostname.
- [FAQ](docs/faq.md): whether it needs root, what it changes on the node, what happens when
  Cloudflare is down, clusters, cost, and how it differs from running `cloudflared` by hand.
- [Annotations](docs/annotations.md): everything you can write in the Notes, and what is
  rejected.
- [Cloudflare token](docs/cloudflare-token.md): the permissions, how to make the token,
  and how pco names what it creates.
- [Architecture](docs/architecture.md): the parts, the cycle, the path of a request and
  the one writer.
- [Identity](docs/identity.md): how pco proves that a guest owns an address.
- [Networking](docs/networking.md): the three ways to a guest, the legs and the service
  addresses, the managed network with its consent and its isolation, and what to check.
- [Security](docs/security.md): the threat model, the identity levels against five
  attackers, the egress filter of the connectors, and where the secrets live.
- [Operations](docs/operations.md): the daemon, the store, the cycle, exit codes and
  upgrades.
- [Profiles](docs/profiles.md): host and appliance side by side.
- [Appliance](docs/appliance.md): pco in a container of its own, its install, its rules,
  upgrades and recovery.
- [Troubleshooting](docs/troubleshooting.md): reading `pco status`, `pco doctor` and
  `pco diagnose`, and the problems that come up.
- [Uninstall](docs/uninstall.md): taking pco off a node, and recovering after a lost
  store.
- Reference: [the commands](docs/cli/index.md), [settings](docs/settings.md),
  [files](docs/files.md), [problems](docs/problems.md) and the
  [glossary](docs/glossary.md).

## Development

Go 1.26 builds it.

    make build          # bin/pco
    make test           # go test with the race detector
    make lint           # golangci-lint
    make test-scripts   # the installer and release scripts; needs shellcheck, and gpg, gpgv or sqv for the signature checks
    make snapshot       # builds the .deb packages into dist/, without signing
    make docs           # builds the documentation site; needs Node, see site/README.md
    make docs-lint      # checks the pages, their links and the images

The Makefile passes the build tag `nomsgpack`; see [Operations](docs/operations.md) for
why. How a release is made is in [packaging/RELEASING.md][releasing], which the package
does not ship, and how the site is built is in [site/README.md][site].

## Contributing

Issues and pull requests are welcome: [CONTRIBUTING.md](CONTRIBUTING.md) says what makes a change
easy to take, and everyone follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Report a vulnerability through GitHub's private reporting, as [SECURITY.md][security]
describes; it also has the fingerprint of the release key and how to verify a release. What
pco protects, and where each protection stops, is in [Security](docs/security.md).

## Licence

MIT, see [LICENSE][licence]. The package ships it as `/usr/share/doc/pco/copyright`.

pco is not affiliated with Proxmox Server Solutions GmbH or Cloudflare, Inc.

[releases]: https://github.com/anaryk/proxmox-cloudflared-operator/releases
[releasing]: https://github.com/anaryk/proxmox-cloudflared-operator/blob/main/packaging/RELEASING.md
[security]: https://github.com/anaryk/proxmox-cloudflared-operator/blob/main/SECURITY.md
[site]: https://github.com/anaryk/proxmox-cloudflared-operator/blob/main/site/README.md
[licence]: https://github.com/anaryk/proxmox-cloudflared-operator/blob/main/LICENSE
