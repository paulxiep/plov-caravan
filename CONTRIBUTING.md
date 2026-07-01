<!-- Goes live when committed and the CLA Assistant Lite gate is active. -->
<!-- See LICENSING_STRATEGY.md for governance context. -->

# Contributing to Caravan

Thanks for your interest in caravan. Issues, discussion, and well-scoped
PRs are welcome. See
[`docs/development_plan.md`](docs/development_plan.md) for the current
state and roadmap.

## License

caravan is released under [Apache License 2.0](LICENSE). All four
`caravan-rpc` SDK packages (PyPI, crates.io, npm, Go) carry the same
license.

## Contributor License Agreement

Before any contribution can be merged, you must sign one of the
following:

- [`CLA-individual.md`](CLA-individual.md) — if you are contributing on
  your own behalf.
- [`CLA-corporate.md`](CLA-corporate.md) — if you are contributing as
  an employee or on behalf of a corporation. Your employer should sign
  this and list you as a Designated Employee.

The CLA is a **License Grant** — you keep your copyright, but you give
the project a perpetual, sublicensable license to your contribution.
This is the standard pattern for single-sponsor open-source projects:
it ensures the project can evolve its license if circumstances ever
require it. caravan currently ships under Apache 2.0 and has no plans
to change that.

If signing a CLA is a hard "no" for you on principle, we understand,
and you remain welcome to fork, file issues, and discuss the project.
We can't merge un-CLA'd contributions, but the conversation is still
valuable.

### How to sign

Open your PR as usual. A bot (CLA Assistant Lite) checks whether you've
signed and, if not, comments with a link to the CLA. To sign the
individual CLA, post this comment on the PR:

> I have read the CLA Document and I hereby sign the CLA

Your signature is recorded in this repo on the `cla-signatures` branch.
Corporate contributions use `CLA-corporate.md`; contact the maintainer to
arrange the corporate signature, since the bot gates the individual CLA
only.

### Third-party code in contributions

If your contribution includes any code that you did not author yourself
(for example, vendored dependencies, ported code from another open-source
project, or AI-generated code that may carry obligations from its training
data), call this out explicitly in the PR description:

- Identify the original source, its license, and its copyright holders.
- Confirm the original license is compatible with Apache 2.0.
- Preserve the original copyright and license notices in the contributed
  files.

If you're unsure whether your contribution includes third-party content,
ask in the PR or open an issue first. We'd rather sort this out before
merge than after.

## Filing issues

- **Bugs**: include the caravan command you ran, the target you were
  compiling for, the relevant `caravan.yaml` excerpt, and the actual vs
  expected behavior.
- **SDK issues**: specify the language (Python / Rust / TypeScript / Go)
  and version of `caravan-rpc`.
- **Design questions**: prefer GitHub Discussions over Issues if the
  question doesn't have a clear actionable outcome.

## Opening a PR

1. Fork the repo and create a feature branch from `main`.
2. Make your change. Keep PRs scoped — one logical change per PR is
   easier to review than a sprawling cleanup.
3. Run the relevant test suite locally:
   - Compiler (Go): `go test ./...`
   - Python SDK: `pytest` in `rpc/python/`
   - Rust SDK: `cargo test` in `rpc/rust/`
   - TypeScript / Go SDK packages: see their respective READMEs.
4. Sign the CLA (see above) if you haven't already.
5. Open a PR against `main`. Describe what changed and why.

## Code style

- **Go** (compiler): standard `gofmt` + `go vet`.
- **Python** (SDK): `ruff` + `pyright`; match the existing style of
  `rpc/python/`.
- **Rust** (SDK): `cargo fmt` + `cargo clippy`; match `rpc/rust/`.
- **TypeScript / Go SDK packages**: language-idiomatic defaults; TBD
  once those packages move past 0.0.1 placeholders.

## Scope and load-bearing claims

caravan has a specific thesis (yaml-line changes alone flip a seam's
dispatch mode without source-code edits). Contributions that
strengthen or stress-test that thesis are higher priority than
tangential improvements. Before opening a large PR, consider opening
an Issue first to align on scope.

See [`docs/thesis.md`](docs/thesis.md) for the load-bearing claim and
[`docs/development_plan.md`](docs/development_plan.md) for milestones.

## Conduct

Be respectful and assume good faith. We don't have a formal Code of
Conduct yet; the operating norm is "act like an adult."

## Questions

Open an Issue or start a Discussion on GitHub.
