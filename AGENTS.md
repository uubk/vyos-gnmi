# vyos-gnmi

vyos-gnmi is a gNMI gateway for VyOS routers running the rolling release. VyOS has no gNMI of its own; the gateway presents a router's configuration as a YANG-modelled tree and turns changes to that tree into one commit through the VyOS HTTP API.

VyOS describes its configuration in XML interface definitions. From those, at a pinned VyOS build, `defs/` builds the schema (`schema/`), which is committed together with the YANG module generated from it (`yang/`). `data/` holds configurations as trees of that schema. The schema and the trees work without a router, so other tools can use them as a library.

`state/` holds the router's operational state, read through its GraphQL API with query operations only; the one exception, a show command for what a query of the pinned build fails to answer, is named in `KNOWN_ISSUES.md`. Each area (interfaces, neighbours, LLDP) is a module of read-only data of its own: a schema written in Go, from which its YANG module under `yang/` is generated, and a `Read` that turns the router's answers into a tree of it. A poller per area keeps it current and is what the gNMI server serves. A new area is a file in `state/` with its schema and its `Read`, named in `state.Areas` and in `STATE_MODULES` of the `Makefile`, then `make generate`; the server, the gateway and the other areas stay as they are.

## What not to write

- **No documentation.** What relates to the code, an agent can reconstruct
  from the code. What is meant for people is written by people. Do not add
  doc pages, and do not extend `README.md` unless asked.
- **No specs, plans or task files in the repository.** Keep them outside it,
  or uncommitted.
- **Never commit `.superpowers/`.**
- `KNOWN_ISSUES.md` is the one exception: when you find or defer a problem,
  add a short entry; when you fix one, remove its entry.

## Comments

Keep comments terse. Saying what a file is for, or explaining an algorithm or
a non-obvious constraint, is fine. Restating a function in prose is not:
people can read the code.

- Say what the code is, in the present tense.
- Nothing about how the code came to be: no plans, designs, tasks, review
  rounds, dates, names, or history ("no longer", "used to", "moved from").
- Measured facts about third-party software, with its version, are welcome.

## Before writing code

- **Look in the shared layer first**: `schema/` and `data/` know the model
  and its trees and nothing of gNMI or the HTTP API. If two packages need
  the same thing about a tree, it goes into `data/`. Never copy code from a
  sibling.
- **No compatibility code.** Nothing is deployed. Change the schema, the
  YANG module and wire contracts directly; no shims, upgrade paths or
  fallbacks for older builds.
- **Only the documented VyOS HTTP API and the published XML definitions.**
  Nothing that depends on files or libraries on the router.

## Go

- Format with `gofmt`; keep `make lint` clean.
- Errors: wrap with `%w` and context, return them, handle each once. Log
  with `log/slog` through the logger you were handed, not the global one.
- Pass `context.Context` first; every goroutine has an owner that stops it.
- `schema/vyos.json` and the YANG module under `yang/` are generated from
  the VyOS definitions at the pin in the `Makefile`. After a change of the
  pin or of the generator run `make generate` and commit the generated
  files.
- Tests are table-driven where cases share a shape. Put shared helpers in a
  test package, not in a copy. No test hooks as mutable package variables.
- Export only what another package uses.
- One name for one fact: constants defined once, never string literals at
  the use site.
- A `main` only parses flags and calls into a package.
- The same situation behaves the same for every node. A deliberate
  difference gets a comment that says why.
- Split a file that passes roughly 2000 lines or mixes concerns.

## Checks before you call it done

- `make lint` runs golangci-lint. Fix what it reports; a `//nolint` needs a
  reason on the same line.
- `gofmt -l .`, `make test`. The test of the generated YANG module also
  validates it with `yanglint` when that is installed.
- After a pin or generator change: `make generate`, and the diff of the
  generated files is committed with it.
- `make lab-test` runs the tests against a real router, given
  `VYOS_LAB_URL` and `VYOS_LAB_KEY`.
