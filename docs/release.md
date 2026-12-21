# Releasing afm

afm runs only from a tagged release (see the README). A release is a `v*` tag on a commit on main
whose CI run is green; `afm self-update` installs it only then.

## Before tagging

1. Check main's CI run on the commit is green.
2. Run the end-to-end UI suite on that commit:

   ```sh
   make e2e
   ```

   It builds the UI and afm, starts a real `afm serve` on a throwaway store and port with fake
   Claude CLI, GitHub CLI and a file tracker, and drives the UI in headless Chromium. It takes a few
   minutes. A failure lists each failed flow with its screenshot under `web/e2e/test-results`, and
   the server's own log is in the temporary directory the run prints at the end.

   Without Node and a browser on hand, run the `e2e` workflow instead (Actions tab, or
   `gh workflow run e2e.yml --ref main`). Pull request CI does not run it.

3. Tag only when both are green.
