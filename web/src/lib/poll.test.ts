import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { steadyPoll } from "./poll";

// slowRead is a read that answers only when the test says so.
function slowRead() {
  const pending: (() => void)[] = [];
  const read = vi.fn(() => new Promise<void>((resolve) => pending.push(resolve)));
  const answer = () => pending.shift()?.();
  return { read, answer };
}

describe("steadyPoll", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("reads at once, then every interval after each answer", async () => {
    const { read, answer } = slowRead();
    const p = steadyPoll(read, 5_000);
    expect(read).toHaveBeenCalledTimes(1);
    answer();
    await vi.advanceTimersByTimeAsync(4_999);
    expect(read).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(read).toHaveBeenCalledTimes(2);
    p.stop();
  });

  it("never sends a second read while one is unanswered", async () => {
    const { read, answer } = slowRead();
    const p = steadyPoll(read, 5_000);
    await vi.advanceTimersByTimeAsync(60_000);
    p.nudge();
    p.nudge();
    expect(read).toHaveBeenCalledTimes(1);
    answer();
    await vi.advanceTimersByTimeAsync(0);
    p.stop();
  });

  it("stretches the interval to the time the last answer took", async () => {
    const { read, answer } = slowRead();
    const p = steadyPoll(read, 5_000);
    await vi.advanceTimersByTimeAsync(30_000);
    answer();
    await vi.advanceTimersByTimeAsync(29_999);
    expect(read).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(read).toHaveBeenCalledTimes(2);
    p.stop();
  });

  it("folds nudges during a read into one read, spaced by the last answer's time", async () => {
    const { read, answer } = slowRead();
    const p = steadyPoll(read, 5_000);
    await vi.advanceTimersByTimeAsync(2_000);
    p.nudge();
    p.nudge();
    answer();
    await vi.advanceTimersByTimeAsync(1_999);
    expect(read).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(read).toHaveBeenCalledTimes(2);
    p.stop();
  });

  it("reads at once on a nudge when idle and the last answer was quick", async () => {
    const { read, answer } = slowRead();
    const p = steadyPoll(read, 5_000);
    answer();
    await vi.advanceTimersByTimeAsync(100);
    p.nudge();
    await vi.advanceTimersByTimeAsync(0);
    expect(read).toHaveBeenCalledTimes(2);
    p.stop();
  });

  it("keeps polling after a read fails", async () => {
    const read = vi.fn(() => Promise.reject(new Error("down")));
    const p = steadyPoll(read, 5_000);
    await vi.advanceTimersByTimeAsync(5_000);
    expect(read).toHaveBeenCalledTimes(2);
    p.stop();
  });

  it("reads no more once stopped", async () => {
    const { read, answer } = slowRead();
    const p = steadyPoll(read, 5_000);
    p.stop();
    answer();
    p.nudge();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(read).toHaveBeenCalledTimes(1);
  });
});
