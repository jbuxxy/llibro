# Contributing

Thanks for helping. Bug reports, fixes and small focused features are welcome; for anything larger, open an issue first so we can agree on the approach.

## Setup

You need Docker and [bun](https://bun.sh); no Go or Node on the host.

- `scripts/test.sh -count=1 ./...` builds the web app and runs the Go tests in a container, against SQLite and a throwaway Postgres, with the same trimmed ffmpeg the image ships.
- `scripts/go.sh <args>` runs any `go` command the same way (`scripts/go.sh vet ./...`).
- `cd web && bun install && bun run check` type-checks the Svelte app; `bun run dev` serves it with hot reload (point its proxy at a running Llibro).
- `docker build -f deploy/Dockerfile -t llibro:dev .` builds the image.

## Guidelines

- **UI:** follow [docs/style-guide.md](docs/style-guide.md): Title Case for headings, buttons, labels and badges; sentence case for sentences; status and errors shown on the thing they're about.
- **Tests:** add or update a test for behavior you change; Go tests live beside the code.
- **Commits:** conventional subjects (`feat(scope): …`, `fix(scope): …`, `docs: …`). Release notes are built from them: `feat` and `fix` commits appear in the next release; `docs`, `chore`, `ci`, `test`, `build` and `style` don't.
- **Formatting:** `gofmt` for Go; keep Svelte and TypeScript consistent with the surrounding code.
- **No personal details** in code, tests or screenshots: use `example.com`, placeholder paths and made-up names.

By contributing you agree your work is released under the [MIT License](LICENSE).
