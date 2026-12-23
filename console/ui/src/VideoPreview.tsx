import { useRef, useState } from "react";

export function VideoPlayer({ vast, eventToken, impressionURL, width, height }: {
  vast: string; eventToken: string; impressionURL: string; width: number; height: number;
}) {
  const sent = useRef(false);
  const player = useRef<HTMLVideoElement>(null);
  const [muted, setMuted] = useState(true);
  const [status, setStatus] = useState("");
  const doc = new DOMParser().parseFromString(vast, "application/xml");
  const file = doc.querySelector('InLine Linear MediaFile[type="video/mp4"][delivery="progressive"]');
  const raw = file?.textContent?.trim() ?? "";
  let media: URL | undefined;
  try { media = new URL(raw); } catch { /* Invalid VAST media URL. */ }
  if (doc.querySelector("parsererror") || !media || !["http:", "https:"].includes(media.protocol))
    return <p role="alert">VAST 视频素材格式无效。</p>;
  async function impression() {
    if (sent.current) return;
    sent.current = true;
    setStatus("正在记录曝光…");
    try {
      const response = await fetch(impressionURL, { method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ event_token: eventToken, event_id: crypto.randomUUID(),
          occurred_at: new Date().toISOString() }) });
      if (!response.ok) throw new Error("impression");
      const body = await response.json();
      setStatus(body.status === "accepted" || body.status === "duplicate" ? "曝光已记录" : "曝光未被接受");
    } catch { setStatus("曝光记录失败"); }
  }
  return <div>
    <video ref={player} src={media.href} autoPlay muted={muted} controls playsInline width={width} height={height}
      style={{ maxWidth: "100%", height: "auto" }} onPlaying={() => void impression()}
      onVolumeChange={(event) => setMuted(event.currentTarget.muted)} />
    <button type="button" className="accent" onClick={() => {
      if (!player.current) return;
      player.current.muted = !player.current.muted;
      setMuted(player.current.muted);
      if (player.current.paused) void player.current.play().catch(() => {});
    }}>{muted ? "开启声音" : "静音"}</button>
    <p role="status">{status}</p>
    <details><summary>查看实际 VAST XML</summary><pre>{vast}</pre></details>
  </div>;
}
