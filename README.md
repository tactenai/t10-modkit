# t10-modkit

> **Part of [t10](https://github.com/tactenai/t10)**, the self-hosted platform for AI agents that act for a whole team, each with the permissions of the person who asked. Start there to run everything in about five minutes, and star it if it helps.

Shared Go plumbing for t10's services: live org reads (`people`), random IDs
(`ids`), keyset cursors (`page`), Postgres migrations (`pgdb`), request traces
(`telemetry`), JSON bodies and the error body (`httpjson`), web sign-in
(`websession`), the app frame (`frame`), docs over MCP (`docsmcp`), a module's
ontology, with its stores and clients (`ontology`), what every business module's
service answers (`module`), the service's own token (`svcauth`), a reader for
other services' feeds (`feed`), a module event emitter (`events`), shared
setting rules (`config`), and the token verifier (`verifier`, a copy of
auth-server's). Business policy
stays in each consumer. `people.Member` always reads fresh; its separate reports
cache is not suitable for knowledge membership authorization.

Run `make test`, or `make db-up` and `make test-db` for `pgdb`'s tests against Postgres. Workspace consumers carry a
source snapshot in `third_party/t10-modkit` and a local replacement in go.mod,
so builds never need a sibling checkout. Each snapshot holds only the packages
its repo imports, and the packages those import, worked out from the code. Refresh snapshots with
`./scripts/sync-modkit.sh` in the workspace and check parity with
`./scripts/check-modkit.sh`. Modules made from t10-template import a tagged
release instead, once this repository is published and tagged.

Extraction is incremental. `verifier` stays equal to auth-server's, which the workspace's
`make check` compares;
route guard composition and scheduler locks remain to be extracted.

Source packages were extracted from t10-collab and retain its Apache 2.0 license; see [LICENSE](LICENSE).
