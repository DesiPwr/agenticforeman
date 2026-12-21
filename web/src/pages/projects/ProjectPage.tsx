import { useCallback, useEffect, useState } from "react";
import type { ApiClient } from "@/api/client";
import type { Project, ProjectChange, Settings } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { alertClass, Field, fieldClass, Section, type Refusal } from "./fields";
import { History } from "./History";
import { changesOf, ProjectForm, valuesOf } from "./ProjectForm";
import { SettingsForm } from "./SettingsForm";
import { TryPanel } from "./TryPanel";

// byKey keeps who is making changes in this browser, so a person types
// their name once.
const byKey = "afm.by";
const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

// ProjectPage is one project in Setup's side panel: its own fields, other repos and checks, and its settings, each
// edited in place, its history of changes, and Try the stack.
export function ProjectPage({ client, name }: { client: ApiClient; name: string }) {
  const [trying, setTrying] = useState(false);
  const [project, setProject] = useState<Project>();
  const [settings, setSettings] = useState<Settings>();
  const [history, setHistory] = useState<ProjectChange[]>();
  const [error, setError] = useState<string>();
  const [by, setBy] = useState(() => window.localStorage.getItem(byKey) ?? "");
  const [byError, setByError] = useState<string>();

  const readHistory = useCallback(() => {
    client.projectHistory(name).then(setHistory, (err: unknown) => setError(message(err)));
  }, [client, name]);

  useEffect(() => {
    client.project(name).then(setProject, (err: unknown) => setError(message(err)));
    client.projectSettings(name).then(setSettings, () => {});
    readHistory();
  }, [client, name, readHistory]);

  function changeBy(v: string) {
    setBy(v);
    setByError(undefined);
    window.localStorage.setItem(byKey, v);
  }

  // A refusal of "by" is shown next to the name, which the page holds.
  const onRefused = (r: Refusal) => {
    if (r.field !== "by") return false;
    setByError(r.text);
    return true;
  };

  if (!project) {
    return error ? (
      <p role="alert" className={alertClass}>
        Project {name}: {error}
      </p>
    ) : (
      <p className="text-muted">Loading project {name}…</p>
    );
  }
  const values = valuesOf(project);
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="m-0 text-xl font-bold tracking-tight break-all">{project.name}</h2>
        <Button variant="ghost" className="border border-line" disabled={trying} onClick={() => setTrying(true)}>
          Try the stack
        </Button>
      </div>
      {trying && <TryPanel client={client} project={name} onClose={() => setTrying(false)} />}
      <Card className="py-3.5">
        <div className="max-w-sm">
          <Field id="project-by" label="Your name" hint="Kept with each change you make, in the history" error={byError}>
            {(p) => <input {...p} className={fieldClass} value={by} autoComplete="name" onChange={(e) => changeBy(e.target.value)} />}
          </Field>
        </div>
      </Card>
      <Section id="project-fields" title="Project">
        <p className="m-0 text-muted">Runs already building keep what they started with; the next run takes a change.</p>
        <ProjectForm
          initial={values}
          label="Project"
          submit="Save project"
          onRefused={onRefused}
          save={async (v) => {
            // values is the project as last kept, so only what differs
            // from it is sent.
            const edit = changesOf(values, v);
            if (Object.keys(edit).length === 0) return "Nothing to save: no field changed.";
            setByError(undefined);
            setProject(await client.updateProject(name, by.trim(), edit));
            readHistory();
            return "Saved. The next run takes it.";
          }}
        />
      </Section>
      <Section id="project-settings" title="Settings">
        {settings ? (
          <SettingsForm
            initial={settings}
            onRefused={onRefused}
            save={async (edit) => {
              setByError(undefined);
              const kept = await client.setProjectSettings(name, by.trim(), edit);
              setSettings(kept);
              readHistory();
              return kept;
            }}
          />
        ) : (
          <p className="m-0 text-muted">Loading the settings…</p>
        )}
      </Section>
      <Section id="project-history" title="History">
        <History changes={history} />
      </Section>
    </>
  );
}
