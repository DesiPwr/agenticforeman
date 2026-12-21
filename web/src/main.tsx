import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { createClient, readCsrf } from "./api/client";
import { subscribeEvents } from "./api/events";
import "./index.css";

const client = createClient({ fetch: (url, init) => window.fetch(url, init), csrf: readCsrf(document) });
const root = document.getElementById("root");
if (root) {
  createRoot(root).render(
    <StrictMode>
      <App client={client} events={subscribeEvents} />
    </StrictMode>,
  );
}
