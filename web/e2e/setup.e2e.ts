import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import process from "node:process";
import { expect, go, test, type Afm } from "./fixtures";

// The Setup screen: what afm does without asking, adding a repo
// from its address, connections and their Needs you items, and logs.

interface Switch {
  name: string;
  label: string;
  on: boolean;
}

interface Feed {
  items: { id: string; server: string; kind: string; title: string }[];
}

const switches = (afm: Afm) => afm.api<Switch[]>("GET", "/switches");

// sessionSwitches is this server's line under Switches in afm inbox: what
// the operator's Claude session reads to merge without asking and to reach
// them when away (docs/operator-session.md, sections 4 and 4a).
function sessionSwitches(afm: Afm): string {
  const out = execFileSync(afm.bin, ["inbox"], {
    env: { ...process.env, HOME: afm.home, AFM_API_ADDR: afm.addr, AFM_API_TOKEN_FILE: afm.tokenFile },
    encoding: "utf8",
  });
  const lines = out.split("\n");
  const at = lines.indexOf("Switches");
  return at < 0 ? `no Switches in:\n${out}` : (lines[at + 1] ?? "");
}

// The re-run and ask-again switches are seen changing what afm does in
// switches.e2e.ts. Automatic merging and reaching the operator when away
// are done by the operator's Claude session, which afm inbox tells: this
// flow flips them on Setup and sees afm inbox say so, and with merging off
// sees a ready pull request put to a person as a Merge item.
test("flipping each switch on Setup is held by the server, afm inbox tells the session merging and away, and with automatic merging off a ready pull request is a Merge item", async ({ page, afm }) => {
  await go(page, "#/setup?section=switches");
  const before = await switches(afm);
  expect(before.map((s) => s.name).sort()).toEqual(["merge_ready", "reach_when_away", "reask_reviewers", "rerun_failed_check"]);
  for (const s of before) {
    const sw = page.getByRole("switch", { name: s.label });
    await expect(sw).toHaveAttribute("aria-checked", String(s.on));
    await sw.click();
    await expect(sw).toHaveAttribute("aria-checked", String(!s.on));
    // The server holds it: what afm reads when it decides is the flip.
    await expect.poll(async () => (await switches(afm)).find((x) => x.name === s.name)?.on).toBe(!s.on);
  }
  // A reload reads them back from the server, set by the person who flipped them.
  await page.reload();
  for (const s of before) {
    await expect(page.getByRole("switch", { name: s.label })).toHaveAttribute("aria-checked", String(!s.on));
  }
  // Merging and away both on, flipped on Setup: afm inbox tells the session so.
  const setOnSetup = async (name: string, on: boolean) => {
    const s = before.find((x) => x.name === name);
    if (!s) throw new Error(`no ${name} switch`);
    const sw = page.getByRole("switch", { name: s.label });
    if ((await sw.getAttribute("aria-checked")) !== String(on)) await sw.click();
    await expect(sw).toHaveAttribute("aria-checked", String(on));
  };
  await setOnSetup("merge_ready", true);
  await setOnSetup("reach_when_away", true);
  await expect.poll(() => sessionSwitches(afm)).toBe("automatic merging: on; reach you when away: on");
  await setOnSetup("reach_when_away", false);
  await expect.poll(() => sessionSwitches(afm)).toBe("automatic merging: on; reach you when away: off");
  // Automatic merging off: the session is told, and a ready pull request
  // waits for a person as a Merge item.
  await setOnSetup("merge_ready", false);
  await expect.poll(() => sessionSwitches(afm)).toBe("automatic merging: off; reach you when away: off");
  await expect
    .poll(async () => (await afm.api<Feed>("GET", "/feed")).items.some((it) => it.server === "" && it.kind === "merge"), { timeout: 60_000 })
    .toBe(true);
  // Put the rest back as they were, for the other flows.
  for (const s of before) await afm.api("PUT", `/switches/${s.name}`, { on: s.on, by: "e2e" });
});

// gadgets makes a repo afm has not seen, a bare repo whose path ends in
// acme/gadgets.git, with trunk as its default branch and a Makefile with
// lint and test targets.
function gadgets(dir: string): string {
  const env = {
    ...process.env,
    GIT_AUTHOR_NAME: "afm e2e",
    GIT_AUTHOR_EMAIL: "e2e@example.com",
    GIT_COMMITTER_NAME: "afm e2e",
    GIT_COMMITTER_EMAIL: "e2e@example.com",
    GIT_CONFIG_NOSYSTEM: "1",
  };
  const git = (cwd: string, ...args: string[]) => execFileSync("git", args, { cwd, env, stdio: "pipe" });
  const remote = join(dir, "acme", "gadgets.git");
  mkdirSync(remote, { recursive: true });
  git(remote, "init", "--bare", "-b", "trunk");
  const work = mkdtempSync(join(tmpdir(), "afm-e2e-gadgets-"));
  git(work, "init", "-b", "trunk");
  writeFileSync(join(work, "Makefile"), "lint:\n\ttrue\n\ntest:\n\ttrue\n");
  writeFileSync(join(work, "go.mod"), "module example.com/gadgets\n\ngo 1.24\n");
  git(work, "add", ".");
  git(work, "commit", "-m", "chore: start");
  git(work, "push", remote, "trunk");
  rmSync(work, { recursive: true, force: true });
  return remote;
}

test("+ Add a repo reads an address's base and checks for the person to confirm, and adds the project", async ({ page, afm }) => {
  const address = gadgets(mkdtempSync(join(tmpdir(), "afm-e2e-remotes-")));
  await go(page, "#/setup?section=repos");
  await page.getByRole("button", { name: "Add a repo" }).click();
  await page.getByLabel("Repository address").fill(address);
  await page.getByRole("button", { name: "Read the repo" }).click();
  await expect(page.getByLabel("Base branch")).toHaveValue("trunk", { timeout: 30_000 });
  await expect(page.getByLabel("Project name")).toHaveValue("gadgets");
  await expect(page.getByRole("textbox", { name: "Checks" })).toHaveValue("make lint\nmake test");
  await page.getByRole("button", { name: "Confirm and add" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Added gadgets." })).toBeVisible();
  const p = await afm.api<{ name: string; options: { Base: string; Checks: string[]; GitHubRepo: string } }>("GET", "/projects/gadgets");
  expect(p.options).toMatchObject({ Base: "trunk", Checks: ["make lint", "make test"], GitHubRepo: "acme/gadgets" });
  await expect(page.getByRole("list", { name: "Projects" }).getByRole("link", { name: "gadgets", exact: true })).toBeVisible();
});

test("a connection that goes down turns red with what to do and raises a Needs you item, and coming back clears it", async ({ page, afm }) => {
  const signedOut = join(afm.home, "gh-signed-out");
  const githubItem = async () => (await afm.api<Feed>("GET", "/feed")).items.some((it) => it.server === "" && it.id === "connection:github");
  try {
    writeFileSync(signedOut, "");
    await go(page, "#/setup?section=connections");
    const conns = page.getByRole("list", { name: "Connections" });
    await page.getByRole("button", { name: "Check again" }).click();
    const github = conns.getByRole("listitem").filter({ hasText: "GitHub" });
    await expect(github).toContainText("Down", { timeout: 30_000 });
    await expect(github).toContainText("Run gh auth login");
    await expect.poll(githubItem, { timeout: 30_000 }).toBe(true);

    // Needs you lists it, and opened in place it has the button that fixes it.
    await go(page, "#/needs");
    const waiting = page.getByRole("list", { name: "Waiting on you" });
    await waiting.getByRole("button", { name: /^GitHub does not answer/ }).click();
    const detail = page.getByRole("region", { name: /^Details: GitHub does not answer/ });
    await expect(detail).toContainText("Run gh auth login");
    await detail.getByRole("link", { name: "Open Connections" }).click();
    await expect(page).toHaveURL(/#\/setup\?section=connections/);

    rmSync(signedOut, { force: true });
    await page.getByRole("button", { name: "Check again" }).click();
    await expect(github).toContainText("Up", { timeout: 30_000 });
    await expect(github).not.toContainText("Run gh auth login");
    await expect.poll(githubItem, { timeout: 30_000 }).toBe(false);
    await go(page, "#/needs");
    await expect(page.getByRole("list", { name: "Waiting on you" }).getByRole("button", { name: /^GitHub does not answer/ })).toHaveCount(0);
  } finally {
    rmSync(signedOut, { force: true });
    await afm.api("GET", "/connections?fresh=1");
  }
});

test("Setup links to the logs, and the logs filter by level", async ({ page, afm }) => {
  await go(page, "#/setup?section=capacity");
  await page.getByRole("link", { name: "Logs, filtered by level" }).click();
  await expect(page.getByRole("dialog", { name: "Logs, latest run" })).toBeVisible();
  await go(page, `#/setup?section=logs&run=${afm.running}`);
  const logs = page.getByRole("dialog", { name: `Logs of run ${afm.running}` });
  const rows = logs.getByRole("table", { name: "Log lines" }).getByRole("row");
  await expect(rows.nth(1)).toBeVisible();
  const levels = async () => (await rows.locator("td:nth-child(2)").allInnerTexts()).map((t) => t.trim());
  expect(await levels(), "the unfiltered log has INFO lines").toContain("INFO");
  await page.getByLabel("Level").selectOption({ label: "Warnings and errors" });
  await expect
    .poll(async () => {
      if (await page.getByText("No log lines match.").isVisible()) return [];
      return (await levels()).filter((l) => l !== "WARN" && l !== "ERROR");
    })
    .toEqual([]);
  await page.getByLabel("Level").selectOption({ label: "Every level" });
  await expect.poll(levels).toContain("INFO");
});
