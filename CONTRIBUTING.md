# Contributing to pco

Thank you for helping. pco runs as root on a hypervisor and holds tokens for Proxmox VE and
Cloudflare, so a change is read with care; this page says what makes one easy to take.

## Before you start

- **A vulnerability** goes to a private report, never to an issue: see [SECURITY.md](SECURITY.md).
- **A bug or an idea** starts as an issue, with the form the repository offers. Say what you ran,
  on which version of pco and Proxmox VE, and what you saw; `pco doctor` and `pco status` often
  say more than a description.
- **A larger change**, a new setting, a new kind of route or a change to what pco proves, starts
  with an issue too, so that its design is agreed before the code is written.

## The change itself

[Development](docs/development.md) has what you need: the toolchain, the build, the tests and
checks, the fakes of Proxmox VE and Cloudflare, and the web interface without a node. In short:

- Work on a branch of your own and open a pull request against `main`. CI runs on every push.
- One change a commit, with its tests and the pages of `docs/` it changes.
- A commit subject is `area: what it does`, in lower case, in the imperative, at most 72
  characters, without a full stop, such as `ui: keep the focus clear of an opened events strip`.
  A body says why, when the subject cannot.
- English, plain, for a Proxmox admin. A comment says why, not what.
- Example data is that of the pages: names under `example.com`, addresses of the documentation
  ranges and of `10.0.0.0/8`, VMIDs from 100 to 199.
- A new dependency needs a reason. The web interface's run-time dependencies may carry the
  licences MIT, ISC, BSD-2-Clause, BSD-3-Clause, Apache-2.0, 0BSD or CC0 only.

Run `make lint test` and, for the web interface, `make ui-test` before you push.

## Conduct

Everyone who takes part follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## Licence

pco is under the [MIT licence](LICENSE). By sending a change you agree that it is published under
it.
