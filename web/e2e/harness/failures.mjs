// Ends the run by naming each flow that failed and its screenshot, so make
// e2e's last lines say what broke and where to look.
import console from "node:console";

export default class Failures {
  constructor() {
    this.failed = [];
  }

  onTestEnd(test, result) {
    if (result.status === "passed" || result.status === "skipped") return;
    const shot = result.attachments.find((a) => a.name === "screenshot" && a.path);
    this.failed.push({ title: test.titlePath().filter(Boolean).join(" › "), shot: shot?.path, status: result.status });
  }

  onEnd() {
    if (this.failed.length === 0) return;
    console.log(`\n${this.failed.length} e2e flow(s) failed:`);
    for (const f of this.failed) {
      console.log(`  ${f.status}: ${f.title}`);
      console.log(`    screenshot: ${f.shot ?? "none taken"}`);
    }
  }

  printsToStdio() {
    return false;
  }
}
