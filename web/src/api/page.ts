import { csrfHeader, readCsrf, refusal, type Fetch } from "./client";

// Page is how a call outside the frozen API client reaches the page's own
// server: its fetch and the token afm serve wrote into the page.
export interface Page {
  fetch: Fetch;
  csrf: string;
}

export function thisPage(): Page {
  return { fetch: (url, init) => window.fetch(url, init), csrf: readCsrf(document) };
}

// post sends body to path as the API client does, and answers the reply,
// or throws the server's refusal.
export async function post<T>(path: string, body: unknown, page: Page): Promise<T> {
  const res = await page.fetch(path, {
    method: "POST",
    credentials: "same-origin",
    headers: { Accept: "application/json", "Content-Type": "application/json", [csrfHeader]: page.csrf },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw await refusal(res);
  return (await res.json()) as T;
}
