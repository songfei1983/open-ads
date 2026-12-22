import { useState } from "react";

// Preview an inline VAST response without sending impression events.
export default function VideoPreview() {
  const [xml, setXML] = useState("");
  const [source, setSource] = useState("");
  const [message, setMessage] = useState("");
  function preview() {
    setSource("");
    try {
      const doc = new DOMParser().parseFromString(xml, "application/xml");
      const media = Array.from(doc.querySelectorAll("InLine > Creatives > Creative > Linear > MediaFiles > MediaFile"))
        .find(el => el.getAttribute("type") === "video/mp4" && el.getAttribute("delivery") === "progressive");
      if (doc.querySelector("parsererror") || doc.documentElement.getAttribute("version") !== "4.2" || !media)
        throw new Error();
      const url = new URL(media.textContent?.trim() ?? "");
      if (url.protocol !== "https:" && !(url.protocol === "http:" && ["localhost", "127.0.0.1"].includes(url.hostname)))
        throw new Error();
      setSource(url.href);
      setMessage("预览模式不会发送曝光或产生账务。");
    } catch {
      setMessage("请输入包含渐进式 MP4 的 VAST 4.2 Inline 响应。");
    }
  }
  return (
    <details className="pad">
      <summary>视频 VAST 素材预览</summary>
      <label>VAST XML
        <textarea value={xml} onChange={e => { setXML(e.target.value); setSource(""); setMessage(""); }} />
      </label>
      <button type="button" onClick={preview}>加载视频预览</button>
      <p role="status">{message}</p>
      {source && <video key={source} src={source} controls playsInline width="640" />}
    </details>
  );
}
