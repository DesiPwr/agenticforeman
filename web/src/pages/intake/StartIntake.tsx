import { useState, type FormEvent } from "react";
import type { ApiClient } from "@/api/client";
import type { IntakeDoc, IntakeRequest } from "@/api/types";
import { Button } from "@/components/ui/button";
import { alertClass, Field, fieldClass, Section } from "@/pages/projects/fields";
import { heldFor, isMarkdown, message, nameOf } from "./model";

interface Props {
  client: ApiClient;
  // docs are the documents afm holds, newest first, as GET /intake lists them.
  docs: IntakeDoc[];
  onStarted: (d: IntakeDoc) => void;
  // initial fills the epic and the document this is a new version of.
  initial?: { epic: string; of: string };
}

// StartIntake starts an intake for an epic from an uploaded Markdown
// document, whose text the browser sends: POST /intake reads only text,
// and only Markdown. A new version of a document held for the epic is sent
// as a delta of its latest version, so only its changed clauses are
// reviewed again.
export function StartIntake({ client, docs, onStarted, initial }: Props) {
  const [epic, setEpic] = useState(initial?.epic ?? "");
  const [of, setOf] = useState(initial?.of ?? "");
  const [name, setName] = useState("");
  const [named, setNamed] = useState(false);
  const [version, setVersion] = useState("");
  const [file, setFile] = useState<File>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  const held = heldFor(docs, epic);
  // chosen is the held document this is a new version of; one held for
  // another epic than the one now given is not.
  const chosen = held.find((h) => h.name === of);
  const docName = chosen?.name ?? name;

  function pick(f: File | undefined) {
    setFile(f);
    if (f && !named) setName(nameOf(f.name));
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError(undefined);
    if (!epic.trim() || !file) {
      setError("Give the epic and a Markdown document to upload.");
      return;
    }
    if (!isMarkdown(file.name)) {
      setError(`Only Markdown (.md, .markdown) is read, not ${file.name}.`);
      return;
    }
    if (!docName.trim()) {
      setError("Give the document a name.");
      return;
    }
    const r: IntakeRequest = { name: docName.trim(), epic: epic.trim(), format: "markdown", text: await file.text() };
    if (version.trim()) r.version = version.trim();
    if (chosen) r.delta_from = chosen.latest;
    setBusy(true);
    try {
      onStarted(await client.startIntake(r));
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form aria-label="Start an intake" onSubmit={(e) => void submit(e)}>
      <Section id="intake-start" title="Start an intake">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field id="intake-epic" label="Epic" hint="The epic the tickets go under, such as DEV-10">
            {(p) => <input {...p} className={fieldClass} value={epic} onChange={(e) => setEpic(e.target.value)} />}
          </Field>
          <Field id="intake-of" label="A new version of" hint="A document afm holds for the epic; only what changed is reviewed again">
            {(p) => (
              <select {...p} className={fieldClass} value={chosen?.name ?? ""} onChange={(e) => setOf(e.target.value)}>
                <option value="">Nothing held: a new document</option>
                {held.map((h) => (
                  <option key={h.name} value={h.name}>
                    {h.name} (latest v{h.latest})
                  </option>
                ))}
              </select>
            )}
          </Field>
          <Field id="intake-name" label="Name" hint={chosen ? "The held document's name" : "Used in clause ids; filled from the file name"}>
            {(p) => (
              <input
                {...p}
                className={fieldClass}
                value={docName}
                readOnly={chosen !== undefined}
                onChange={(e) => {
                  setName(e.target.value);
                  setNamed(true);
                }}
              />
            )}
          </Field>
          <Field id="intake-version" label="Version" hint="Empty when the document says it">
            {(p) => <input {...p} className={fieldClass} value={version} onChange={(e) => setVersion(e.target.value)} />}
          </Field>
          <Field id="intake-file" label="Upload a document" hint="Markdown (.md, .markdown)">
            {(p) => <input {...p} type="file" accept=".md,.markdown" className={fieldClass} onChange={(e) => pick(e.target.files?.[0])} />}
          </Field>
        </div>
        {error && (
          <p role="alert" className={alertClass}>
            {error}
          </p>
        )}
        <div>
          <Button type="submit" disabled={busy}>
            Start intake
          </Button>
        </div>
      </Section>
    </form>
  );
}
