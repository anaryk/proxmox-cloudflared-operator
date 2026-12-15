# Changelog

What changed in each release of pco, newest first. The notes of a release on the
[releases page](https://github.com/anaryk/proxmox-cloudflared-operator/releases) carry the same
summary and the list of its commits. Versions follow [semantic versioning](https://semver.org/);
while pco is 0.x, a minor release may change a setting or a command, and its notes say how to
move.

## Unreleased

- The repository has Dependabot for the Go modules, both npm projects and the workflows, and CI
  runs govulncheck.
- Go 1.27.5 and the patched `golang.org/x/net`, `golang.org/x/crypto` and `quic-go`.
- Community files: a contributing guide, a code of conduct, issue and pull request templates and
  this changelog.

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
