# Changelog

What changed in each release of pco, newest first. The notes of a release on the
[releases page](https://github.com/anaryk/proxmox-cloudflared-operator/releases) carry the same
summary and the list of its commits. Versions follow [semantic versioning](https://semver.org/);
while pco is 0.x, a minor release may change a setting or a command, and its notes say how to
move.

## 0.2.0 (2026-12-15)

- The web interface signs users in through OpenID Connect: a button for each openid realm of
  Proxmox VE, whose provider Proxmox VE stays the client of, and a provider of pco's own,
  `PCO_WEB_OIDC_*`, with PKCE, state and nonce and the role from a groups claim. The sign-in page is a
  small card with a button for each way; the password of the appliance and the API token are behind
  a link. `PCO_WEB_SIGNIN` turns ways off, and `PCO_WEB_READER_PRIVILEGE` and
  `PCO_WEB_ADMIN_PRIVILEGE` name the privileges of the two roles. On a node the button of an openid
  realm is on by default, and appears once the cluster has such a realm.
- A logo, in the web interface, the favicon, `pco version` and `pco --help` on a terminal, the
  README and the site.
- Go 1.27.5 and the patched `golang.org/x/net`, `golang.org/x/crypto` and `quic-go`; patched build
  and test tools of the web interface and the site. Dependabot watches the modules, both npm
  projects and the workflows, and CI runs govulncheck.
- The smoke test of the appliance template no longer hangs when the first start installs a new
  systemd.
- Community files: a contributing guide, a code of conduct, issue and pull request templates and
  this changelog; the site has a description, a canonical address and a social picture for each
  page, and a robots.txt.

Upgrade notes: nothing to do. To use a provider, see "Through an OpenID Connect provider" in the
web interface's page.

## 0.1.0 (2026-11-02)

The first release.

- The daemon, the CLI and the web interface: the flow map, routes, guests, networks, the doctor
  and the settings.
- Clusters: an agent on every node, tunnels pinned to a node, and a controller that another node
  takes over when its node is lost.
- The appliance: pco and its connectors in an unprivileged container, with the signed `.deb`
  packages and the amd64 and arm64 appliance templates.
- The installer, which checks the release key it carries.
- cloudflared 2026.10.2 and 2026.10.5 vetted for the templates.
