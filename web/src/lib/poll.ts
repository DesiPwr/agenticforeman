// steadyPoll reads at once and then again every interval, but never faster
// than the server answers: one read at a time, the next one waiting at least
// as long as the last answer took. A nudge (an event the server streamed)
// asks for a read as soon as that allows; nudges during a read become one
// read after it. Without it, a Work answer taking 36 s under a 5 s interval
// stacks six requests on the server.
export function steadyPoll(read: () => Promise<unknown>, every: number) {
  let stopped = false;
  let busy = false;
  let again = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let due = 0;
  let took = 0;
  let ended = 0;

  // want reads after delay, and no sooner than the last answer's time
  // after it came, keeping an earlier read already due.
  const want = (delay: number) => {
    if (stopped) return;
    if (busy) {
      again = true;
      return;
    }
    const now = Date.now();
    const at = Math.max(now + delay, ended + took);
    if (timer !== undefined && due <= at) return;
    clearTimeout(timer);
    due = at;
    timer = setTimeout(() => void fire(), at - now);
  };

  const fire = async () => {
    timer = undefined;
    busy = true;
    const start = Date.now();
    try {
      await read();
    } catch {
      // The caller shows its own error; polling goes on.
    }
    busy = false;
    ended = Date.now();
    took = ended - start;
    const nudged = again;
    again = false;
    want(nudged ? 0 : Math.max(every, took));
  };

  void fire();
  return {
    nudge: () => want(0),
    stop: () => {
      stopped = true;
      clearTimeout(timer);
    },
  };
}
