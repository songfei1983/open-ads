import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";

const code = readFileSync(new URL("../../ssp/internal/ssp/render/viewability.js", import.meta.url), "utf8");

function frame(status = 202, supported = true) {
  const requests = [], timers = new Map();
  let now = 0, emit;
  const image = {complete: true, naturalWidth: 728};
  const document = Object.assign(new EventTarget(), {hidden: false, querySelector: () => image});
  const window = new EventTarget();
  class Observer {
    constructor(cb) { emit = cb; }
    takeRecords() { return []; }
    observe() {}
    disconnect() {}
  }
  vm.runInNewContext(code + '({event_token:"test"})', {
    window, document, IntersectionObserver: supported ? Observer : undefined,
    performance: {now: () => now},
    setTimeout(fn, ms) { timers.set(fn, now + ms); return fn; },
    clearTimeout(fn) { timers.delete(fn); },
    async fetch(path, init) {
      requests.push([path, JSON.parse(init.body)]);
      return {status};
    }
  });
  return {
    document, window, requests,
    ratio(value) {
      emit([{time: now, isIntersecting: value > 0, intersectionRatio: value,
        boundingClientRect: {width: 728, height: 90}}]);
    },
    async advance(ms) {
      const end = now + ms;
      while (timers.size) {
        const [fn, due] = [...timers].sort((a,b) => a[1]-b[1])[0];
        if (due > end) break;
        now = due;
        timers.delete(fn);
        fn();
      }
      now = end;
      await new Promise(resolve => setImmediate(resolve));
    }
  };
}

test("half visible needs a continuous second and only reports once", async () => {
  const f = frame();
  f.ratio(0.5);
  await f.advance(900);
  f.ratio(0.49);
  await f.advance(200);
  f.ratio(0.5);
  await f.advance(999);
  assert.equal(f.requests.length, 1);
  await f.advance(1);
  assert.deepEqual(f.requests[1], ["/sdk/v1/viewability", {event_token: "test", visible: true}]);
  await f.advance(5000);
  assert.equal(f.requests.length, 2);
});

test("hidden time and the last partial second do not qualify", async () => {
  const f = frame();
  f.ratio(1);
  await f.advance(900);
  f.document.hidden = true;
  f.document.dispatchEvent(new Event("visibilitychange"));
  await f.advance(3300);
  f.document.hidden = false;
  f.document.dispatchEvent(new Event("visibilitychange"));
  f.ratio(1);
  await f.advance(800);
  assert.equal(f.requests[1][1].visible, false);
});

test("unsupported, abandoned, unsampled and unbooked impressions have no verdict", async () => {
  for (const scenario of ["unsupported", "abandoned", "unsampled", "duplicate"]) {
    const f = frame(scenario === "duplicate" ? 200 : 202, scenario !== "unsupported");
    if (scenario === "abandoned") f.window.dispatchEvent(new Event("pagehide"));
    if (scenario === "duplicate") f.ratio(1);
    await f.advance(6000);
    assert.equal(f.requests.length, 1);
    assert.equal(f.requests[0][0], "/sdk/v1/impressions");
  }
});

test("opt-in measurement reports only after a new booking", async () => {
  for (const status of [202, 200, 400]) {
    const observations = [];
    const document = {querySelector: () => ({complete: true, naturalWidth: 300, width: 300, height: 250})};
    const window = {};
    window.top = window;
    vm.runInNewContext(code + '({event_token:"test"}, report)', {
      document, window, report: (state, reason) => observations.push([state, reason]),
      async fetch() { return {status}; }
    });
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(observations, status === 202 ? [["unmeasurable", "observer_unavailable"]] : []);
  }
});
