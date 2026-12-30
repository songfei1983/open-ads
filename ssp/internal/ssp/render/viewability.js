(function (event, observe) {
  const image = document.querySelector("img");
  if (!image) return;

  function post(path, data) {
    return fetch("/sdk/v1/" + path, {
      method: "POST", headers: {"Content-Type": "text/plain"},
      credentials: "omit", keepalive: true, body: JSON.stringify(data)
    }).then(response => response.status === 202).catch(() => false);
  }

  function loaded() {
    const booked = post("impressions", {...event, measure_viewability: true});
    // Only the isolated observer supplies a callback. The regular renderer
    // still uses the existing boolean endpoint and sends no new fields.
    function report(state, reason) {
      booked.then(ok => { if (ok) observe(state, reason); });
    }
    if (observe) {
      if (window.top !== window) {
        try { void window.top.location.origin; }
        catch { return report("unmeasurable", "cross_origin"); }
        return report("unmeasurable", "unknown");
      }
      if (!["300x250", "728x90"].includes(image.width + "x" + image.height))
        return report("unmeasurable", "unsupported_size");
      if (typeof IntersectionObserver !== "function")
        return report("unmeasurable", "observer_unavailable");
    }
    if (typeof IntersectionObserver !== "function") return;
    const deadline = performance.now() + 5000;
    let timer, done = false, sampled = false, since = null;
    const observer = new IntersectionObserver(update, {threshold: [0, 0.5]});
    const end = setTimeout(() => {
      update(observer.takeRecords());
      if (!done) finish(sampled ? false : null);
    }, 5000);

    function finish(visible) {
      if (done) return;
      done = true;
      clearTimeout(timer);
      clearTimeout(end);
      observer.disconnect();
      document.removeEventListener("visibilitychange", visibility);
      window.removeEventListener("pagehide", abandon);
      if (observe) {
        if (visible === null) return report("unmeasurable", document.hidden ? "hidden" : "unknown");
        return report(visible ? "viewable" : "not_viewable", "sample");
      }
      if (visible !== null) booked.then(ok => {
        if (ok) post("viewability", {event_token: event.event_token, visible});
      });
    }
    function abandon() { finish(null); }
    function visibility() {
      clearTimeout(timer);
      since = null;
      observer.disconnect();
      if (!document.hidden) observer.observe(image);
    }
    function update(entries) {
      if (done || document.hidden) return;
      for (const entry of entries) {
        if (entry.time > deadline) break;
        if (observe && !(entry.boundingClientRect.width > 0 && entry.boundingClientRect.height > 0))
          return finish(null);
        if (observe && !sampled) report("measurable", "sample");
        sampled = true;
        if (entry.isIntersecting && entry.intersectionRatio >= 0.5 &&
            entry.boundingClientRect.width > 0 && entry.boundingClientRect.height > 0) {
          if (since === null) since = entry.time;
        } else {
          if (since !== null && entry.time - since >= 1000) return finish(true);
          since = null;
        }
      }
      clearTimeout(timer);
      if (since === null || since + 1000 > deadline) return;
      const left = since + 1000 - performance.now();
      if (left <= 0) finish(true);
      else timer = setTimeout(() => update(observer.takeRecords()), left);
    }
    document.addEventListener("visibilitychange", visibility);
    window.addEventListener("pagehide", abandon);
    visibility();
  }
  if (image.complete) {
    if (image.naturalWidth) loaded();
  } else image.addEventListener("load", loaded, {once: true});
})
