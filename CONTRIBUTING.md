# Contributing to gordi

Thanks for looking. Gordi is a coding assistant for the terminal; the [README](README.md) says how to use it.

## Set up

You need Go 1.27; an older Go, from 1.21 on, fetches it by itself. Fork the repo on GitHub, then:

```sh
git clone https://github.com/YOUR-LOGIN/gordi
cd gordi
git remote add upstream https://github.com/alixanderthegreat/gordi
go install ./cmd/gordi
go test ./...
```

The tests should all pass before you change anything. If one doesn't, that is worth an issue by itself.

## Make a change

1. **Open an issue first**, or pick one, so we agree on what should change. Its number goes in your branch's name.
2. **Branch from the latest main:**

   ```sh
   git fetch upstream
   git switch -c your-login/12-short-name upstream/main
   ```

3. **Change one thing**, with a test that fails without it.
4. **Run what CI runs:**

   ```sh
   gofmt -l .        # should print nothing
   go vet ./...
   go test ./...
   ```

5. **Push to your fork** and open a pull request to `main` here.

The tests need no model and no account. The first run takes about a minute.

## Names

Scripts read these, so a check refuses a pull request that doesn't fit.

| What | Form | Example |
|---|---|---|
| Branch | `your-login/ISSUE-short-name`, in lowercase | `ada/12-quiet-start` |
| Commit | a [Conventional Commit](https://www.conventionalcommits.org/en/v1.0.0/) | `fix(tui): a long line wraps` |
| Pull request title | the same | the same |
| Pull request text | a line of its own that names the issue | `Fixes #12` |

The types are `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore` and `revert`. The part in
brackets is what you changed, and can be left out.

To check your names before you push:

```sh
git log --no-merges --format=%s upstream/main.. |
  BRANCH=$(git branch --show-current) TITLE='fix: what you fixed' BODY='Fixes #12' sh scripts/names.sh
```

To reword your last commit: `git commit --amend`. For older ones: `git rebase -i upstream/main`.

## What happens next

GitHub runs `go vet`, the tests and `gofmt` on your pull request. On your first one, it waits until we let it start.

The `main` on GitHub is a copy. We review your pull request on GitHub, then bring your commits, with your name on them, into
our own server, where the checks run again and it is merged. The copy follows by itself, so nobody presses GitHub's
merge button. If your pull request closes without saying "merged", look for your commits in `main`: we will have said
where they went.

## License

gordi is under the [Apache License 2.0](LICENSE), and so is what you send.
