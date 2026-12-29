# Contributing to questwright

questwright is an idle RPG your viewers play while they watch. The design brief in [docs/DESIGN-BRIEF.md](docs/DESIGN-BRIEF.md) is the map — read it before proposing anything big.

## Ground rules

- **Issue first.** Open or pick an issue before starting work, and reference it in the PR (`Closes #N`). One issue per PR.
- **`classic` doesn't change.** The classic ruleset is today's IRC behavior, frozen. The existing `idlerpg` tests are its spec — don't edit them to make a change pass. New rules go in a ruleset of their own.
- **Everything belongs to a world.** Every hero and every piece of game state belongs to a world, even on a self-hosted install with one world (#5 threads the world ID through the store). Don't add new global state.
- **Secrets stay out of config files.** Config names an environment variable (`*_env`), never the value.

## Build and test

```bash
go build ./...
go test -race ./...
golangci-lint run
```

CI also runs gofmt, a `go mod tidy` check, `go vet`, govulncheck, and the tests on Windows, macOS and arm64 Linux. Run the three above before you push and CI rarely surprises you.

Changing the play client? Its browser tests need Chrome or Chromium installed, so they sit behind a build tag — `go test -tags browser -run TestBrowser ./internal/server`. They take a few seconds.

Changing the Postgres store? Its tests skip unless `QUESTWRIGHT_TEST_POSTGRES` is the URL of a Postgres they can create databases on. Use a disposable one:

```bash
docker run -d --rm --name qw-postgres -e POSTGRES_PASSWORD=test -p 127.0.0.1:55432:5432 postgres:18
QUESTWRIGHT_TEST_POSTGRES=postgres://postgres:test@127.0.0.1:55432/postgres go test -race ./store/postgres
```

## Commits

Every commit needs two things. CI checks both on every PR.

**A DCO sign-off.** By signing off you certify the [Developer Certificate of Origin](https://developercertificate.org/) — that you wrote the change, or have the right to submit it under the project's license. There's no CLA.

```bash
git commit -s -m "feat(game): spawn a world boss on raids"
```

Forgot? `git rebase --signoff main` fixes a whole branch.

**A [Conventional Commits](https://www.conventionalcommits.org/) subject.** Types: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`. Scope is optional but preferred. Releases are cut by release-please from these subjects — `feat` and `fix` show up in the changelog, so write them for a reader. Each release with a `feat` in it is also posted on Discord, features only, once its downloads are up.

Keep commits to a single line. Context goes in the PR description.

## Branches and PRs

- Branch names: `<type>/<issue>-<short-slug>` — `feat/7-stream-ruleset`, `fix/31-quest-timeout`.
- PR titles follow the same Conventional Commits format.
- PRs merge with a merge commit. No squash, no rebase.
- Say what changed and why, then a test plan: what you ran and what you saw. Game-rule changes name the test that pins the new behavior. Chat-adapter changes include a run against the real platform or say why they couldn't.

## License

Contributions are licensed under [AGPL-3.0](LICENSE).
