import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { Resources, WorkerHistory, WorkerResources } from "@/api/workers";
import { fakeClient } from "@/test/client";
import { RemoteResources } from "./RemoteResources";

const report = (over: Partial<Resources> = {}): Resources => ({
  machine: "ann-mbp",
  at: "2026-12-14T09:00:00Z",
  cpus: 8,
  load: 1.5,
  cpu_idle: 72,
  memory_total_mb: 32768,
  memory_free_mb: 12288,
  disk_free_mb: 204800,
  docker_disk_free_mb: 0,
  docker_limit_mb: 16384,
  docker_used_mb: 4096,
  agents: [{ name: "builder-1", cpu_percent: 40, memory_mb: 600 }],
  stacks: [{ name: "DEV-7", cpu_percent: 80, memory_mb: 1200 }],
  power: "battery",
  battery_percent: 64,
  woke_at: "2026-12-14T08:30:00Z",
  owner_cpu_percent: 120,
  usage: 0.3,
  weekly_usage: 0.4,
  slots_busy: 1,
  round_trip_ms: 18,
  affordable: 5,
  ...over,
});

const row = (over: Partial<WorkerResources> = {}): WorkerResources => ({
  name: "ann-mbp",
  state: "online",
  servers: [],
  approved: 3,
  affordable: 5,
  slots: 3,
  held: "",
  alerts: [],
  latest: report(),
  ...over,
});

describe("RemoteResources", () => {
  it("says no machines have joined when none has", async () => {
    render(<RemoteResources client={fakeClient()} />);
    const remote = await screen.findByRole("region", { name: "Remote resources" });
    expect(remote).toHaveTextContent("No machines have joined.");
    expect(within(remote).queryByRole("list")).not.toBeInTheDocument();
  });

  it("shows each worker's current figures and what it affords beside what was approved", async () => {
    const client = fakeClient({ workerResources: async () => [row()] });
    render(<RemoteResources client={client} />);
    const item = await screen.findByRole("listitem", { name: "Machine ann-mbp" });
    expect(item).toHaveTextContent("approved 3, can afford 5 now");
    expect(item).toHaveTextContent("12.0 GB free of 32.0 GB");
    expect(item).toHaveTextContent("CPU 72% idle");
    expect(item).toHaveTextContent("200.0 GB disk free");
    expect(item).toHaveTextContent("Docker 4.0 GB of 16.0 GB");
    expect(item).toHaveTextContent("on battery (64%)");
    expect(item).toHaveTextContent("plan usage 30%");
  });

  it("says why a low or busy worker gets no work, and its alerts", async () => {
    const client = fakeClient({
      workerResources: async () => [
        row({ held: "free memory would be 100 MiB", alerts: [{ figure: "disk", value: 1, limit: 2, text: "ann-mbp: free disk is 1 GB, under its limit of 20 GB" }] }),
      ],
    });
    render(<RemoteResources client={client} />);
    const item = await screen.findByRole("listitem", { name: "Machine ann-mbp" });
    expect(item).toHaveTextContent("Gets no work now: free memory would be 100 MiB");
    expect(item).toHaveTextContent("ann-mbp: free disk is 1 GB, under its limit of 20 GB");
  });

  it("updates a row's figures without a reload", async () => {
    let free = 12288;
    const client = fakeClient({ workerResources: vi.fn(async () => [row({ latest: report({ memory_free_mb: free }) })]) });
    render(<RemoteResources client={client} every={20} />);
    const item = await screen.findByRole("listitem", { name: "Machine ann-mbp" });
    expect(item).toHaveTextContent("12.0 GB free");
    free = 4096;
    expect(await within(item).findByText(/4\.0 GB free/)).toBeInTheDocument();
  });

  it("opens a panel with the machine's charts and each agent's and stack's share", async () => {
    const history: WorkerHistory = {
      name: "ann-mbp",
      approved: 3,
      figures: [
        { at: "2026-12-14T08:00:00Z", slots_busy: 1, load: 1, memory_free_mb: 8192, disk_free_mb: 204800, usage: 0.2, round_trip_ms: 15 },
        { at: "2026-12-14T09:00:00Z", slots_busy: 2, load: 2, memory_free_mb: 6144, disk_free_mb: 204000, usage: 0.3, round_trip_ms: 18 },
      ],
      extras: [report({ at: "2026-12-14T08:00:00Z", docker_used_mb: 2048 }), report()],
    };
    const workerHistory = vi.fn(async () => history);
    const client = fakeClient({ workerResources: async () => [row()], workerHistory });
    render(<RemoteResources client={client} />);
    await userEvent.click(await screen.findByRole("button", { name: "Show ann-mbp's figures" }));
    const panel = await screen.findByRole("region", { name: "ann-mbp's figures" });
    expect(workerHistory).toHaveBeenCalledWith("ann-mbp", 24);
    for (const chart of ["Free memory", "Load average", "Free disk", "Docker memory used", "Plan usage"]) {
      expect(within(panel).getByRole("img", { name: new RegExp(`^${chart} over the last 24 hours`) })).toBeInTheDocument();
    }
    const shares = within(panel).getByRole("table", { name: "Shares" });
    expect(shares).toHaveTextContent("builder-1");
    expect(shares).toHaveTextContent("DEV-7");
    expect(within(panel).getByRole("table", { name: "Figures over time" })).toHaveTextContent("6.0 GB");
  });
});
