import { useCallback, useState } from "react";
import type { ApiClient } from "@/api/client";
import { NeedsPage } from "@/pages/needs/NeedsPage";
import { SetupPage } from "@/pages/setup/SetupPage";
import { WorkPage } from "@/pages/work/WorkPage";
import { useRoute } from "@/routes";
import { useShortcuts } from "@/shell/shortcuts";
import { ShortcutsDialog } from "@/shell/ShortcutsDialog";
import { SideNav } from "@/shell/SideNav";
import { TicketPanelHost } from "@/shell/TicketPanel";
import { TopBar } from "@/shell/TopBar";
import { useShell, type Subscribe } from "@/shell/useShell";
import { useTheme } from "@/theme";

// App is the shell around the three screens: Needs you, Work and Setup.
// It reads only afm's API: client for calls, events for the live
// stream. An old page's address lands on the new home of what it showed.
export function App({ client, events }: { client: ApiClient; events: Subscribe }) {
  const route = useRoute();
  const page = route.page;
  const [theme, setTheme] = useTheme();
  const [menuOpen, setMenuOpen] = useState(false);
  const data = useShell(client, events);
  const [help, setHelp] = useState(false);
  const openHelp = useCallback(() => setHelp(true), []);
  useShortcuts(!help, openHelp);
  return (
    <TicketPanelHost client={client} events={events} route={route}>
      <div className="min-h-screen bg-ground text-ink">
        {help && <ShortcutsDialog onClose={() => setHelp(false)} />}
        <TopBar
          client={client}
          onShortcuts={openHelp}
          server={data.server}
          inbox={data.inbox}
          plan={data.plan}
          intakes={data.intakes}
          theme={theme}
          onTheme={setTheme}
          menuOpen={menuOpen}
          onMenu={() => setMenuOpen((o) => !o)}
        />
        <div className="flex flex-wrap items-start">
          <SideNav current={page} inbox={data.inbox} open={menuOpen} onPick={() => setMenuOpen(false)} />
          <main className="flex max-w-[1180px] min-w-0 flex-[999_1_640px] flex-col gap-5 px-4 pt-6 pb-12 sm:px-7">
            {data.signedOut && (
              <p role="alert" className="rounded-[14px] border border-[#FED7AA] bg-[#FFEDD5] p-4 text-[#9A3412]">
                This browser is signed out. Run afm ui to sign in again.
              </p>
            )}
            {page.slug === "needs" ? (
              <NeedsPage client={client} events={events} server={data.server} route={route} />
            ) : page.slug === "work" ? (
              <WorkPage client={client} events={events} route={route} />
            ) : (
              <SetupPage client={client} events={events} route={route} />
            )}
          </main>
        </div>
      </div>
    </TicketPanelHost>
  );
}
