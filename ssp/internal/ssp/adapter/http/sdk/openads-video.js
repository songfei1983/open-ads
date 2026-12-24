// Open Ads Web In-stream player for inline linear VAST 4.2 responses.
(function (root) {
  "use strict";
  function parse(xml) {
    const doc = new DOMParser().parseFromString(xml, "application/xml");
    if (doc.querySelector("parsererror") || doc.documentElement.tagName !== "VAST" ||
        doc.documentElement.getAttribute("version") !== "4.2") throw new Error("Invalid VAST 4.2");
    const linear = doc.querySelector("Ad > InLine > Creatives > Creative > Linear");
    if (!linear) throw new Error("Inline linear creative required");
    const file = Array.from(linear.querySelectorAll("MediaFiles > MediaFile"))
      .find(el => el.getAttribute("type") === "video/mp4" && el.getAttribute("delivery") === "progressive");
    if (!file) throw new Error("Progressive MP4 required");
    const url = new URL(file.textContent.trim(), root.location.href);
    if (url.protocol !== "https:" && !(url.protocol === "http:" && url.hostname === "localhost"))
      throw new Error("Unsupported media URL");
    return { url: url.href };
  }
  function mount(container, xml, onEvent) {
    const creative = parse(xml);
    const video = document.createElement("video");
    video.controls = true;
    video.playsInline = true;
    video.autoplay = true;
    video.defaultMuted = true;
    video.muted = true;
    video.src = creative.url;
    const sound = document.createElement("button");
    sound.type = "button";
    sound.textContent = "开启声音";
    sound.addEventListener("click", () => {
      video.muted = !video.muted;
      if (video.paused) video.play().catch(() => {});
    });
    video.addEventListener("volumechange", () => {
      sound.textContent = video.muted ? "开启声音" : "静音";
    });
    const emitted = new Set();
    const emit = name => {
      if (emitted.has(name)) return;
      emitted.add(name);
      if (typeof onEvent === "function") onEvent(name);
    };
    video.addEventListener("playing", () => emit("start"));
    video.addEventListener("timeupdate", () => {
      if (!Number.isFinite(video.duration) || video.duration <= 0) return;
      for (const [fraction, name] of [[0.25,"firstQuartile"],[0.5,"midpoint"],[0.75,"thirdQuartile"]])
        if (video.currentTime >= video.duration * fraction) emit(name);
    });
    video.addEventListener("ended", () => emit("complete"));
    video.addEventListener("error", () => emit("error"));
    container.appendChild(video);
    container.appendChild(sound);
    return { video, destroy() { video.pause(); video.removeAttribute("src"); video.load(); video.remove(); sound.remove(); } };
  }
  root.OpenAdsVideo = { parse, mount };
})(window);
