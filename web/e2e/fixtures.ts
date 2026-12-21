import { readFileSync } from "node:fs";
import process from "node:process";
import { expect, test as base, type Page } from "@playwright/test";

// State is the seeded server global setup started: its address and token,
// the running run (DEV-3, DEV-4), the plan waiting for approval (DEV-5) and
// the open decision holding DEV-4.
export interface State {
  url: string;
  token: string;
  dir: string;
  running: number;
  waiting: number;
  decision: number;
  // How afm inbox reaches the server: its binary, HOME, address and token
  // file.
  bin: string;
  home: string;
  addr: string;
  tokenFile: string;
  // team is the second server the main one names, and its plan waiting
  // for approval, which starts a run.
  team: { url: string; token: string; approve: number };
  // seeder is cmd/afm-e2e-seed, built once, for flows that seed a server
  // of their own.
  seeder: string;
}

export interface Afm extends State {
  api<T = unknown>(method: string, path: string, body?: unknown): Promise<T>;
}

function readState(): State {
  const file = process.env.AFM_E2E_STATE;
  if (!file) throw new Error("AFM_E2E_STATE is not set: run the suite with make e2e, whose global setup starts afm");
  return JSON.parse(readFileSync(file, "utf8")) as State;
}

// signIn opens a one-time sign-in link, as afm ui does, which lands on the
// app at / with the session cookie set.
async function signIn(page: Page, afm: Afm) {
  const { url } = await afm.api<{ url: string }>("POST", "/ui/sign-in-links", { by: "e2e" });
  await page.goto(url);
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
}

// Every test gets the server and a signed-in page, and fails on any console
// error or uncaught exception the page had, so a screen that throws or a
// call the server refuses is caught wherever it happens. Playwright's
// "use" callback is called provide here, so the React hooks lint does not
// take it for React's use().
export const test = base.extend<{ afm: Afm; consoleErrors: string[] }>({
  // eslint-disable-next-line no-empty-pattern
  afm: async ({}, provide) => {
    const s = readState();
    await provide({
      ...s,
      async api<T>(method: string, path: string, body?: unknown): Promise<T> {
        const res = await fetch(s.url + path, {
          method,
          headers: { Authorization: `Bearer ${s.token}`, "Content-Type": "application/json" },
          body: body === undefined ? undefined : JSON.stringify(body),
        });
        const text = await res.text();
        if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
        return (text ? JSON.parse(text) : undefined) as T;
      },
    });
  },
  // Automatic and on the browser context, so it listens before the page
  // opens and signs in.
  consoleErrors: [
    async ({ context }, provide) => {
      const errors: string[] = [];
      context.on("console", (m) => {
        // A browser asks for /favicon.ico on its own; afm serves none.
        if (m.type() === "error" && !m.location().url.endsWith("/favicon.ico")) errors.push(`console: ${m.text()} (${m.location().url})`);
      });
      context.on("weberror", (e) => errors.push(`uncaught: ${e.error().message}`));
      await provide(errors);
      expect(errors, "the page logged errors").toEqual([]);
    },
    { auto: true },
  ],
  page: async ({ page, afm }, provide) => {
    await signIn(page, afm);
    await provide(page);
  },
});

export { expect };

// allowRefusals drops the browser's own log line for each call the server
// refused, which a refusal flow makes on purpose: every other console error
// still fails the flow.
export function allowRefusals(errors: string[]) {
  for (let i = errors.length - 1; i >= 0; i--) {
    if (/Failed to load resource: the server responded with a status of 4\d\d/.test(errors[i] ?? "")) errors.splice(i, 1);
  }
}

// go opens a page of the app by its hash route, as the side menu does.
export async function go(page: Page, hash: string) {
  await page.evaluate((h) => {
    window.location.hash = h;
  }, hash);
}
