import { useState } from "react";
import demoVideo from "./assets/demo-instream.mp4?url";

const demoURL = new URL(demoVideo, window.location.origin).href;
const demoVAST = `<VAST version="4.2">
  <Ad id="demo-video">
    <InLine>
      <AdSystem>Open Ads Demo</AdSystem>
      <AdTitle>测试彩色视频</AdTitle>
      <Creatives><Creative id="demo-video"><Linear>
        <Duration>00:00:06</Duration>
        <MediaFiles><MediaFile delivery="progressive" type="video/mp4" width="640" height="360">${demoURL}</MediaFile></MediaFiles>
      </Linear></Creative></Creatives>
    </InLine>
  </Ad>
</VAST>`;

// Preview an inline VAST response without sending impression events.
export default function VideoPreview() {
  const [xml, setXML] = useState(demoVAST);
  const [source, setSource] = useState(demoURL);
  const [message, setMessage] = useState("本地示例 · 6 秒 · 640 × 360 · 预览不会产生账务");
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
    <details className="pad" open>
      <summary>视频广告示例 · VAST 4.2</summary>
      <p>点击视频播放可查看本地 In-stream 示例。</p>
      {source && <video key={source} src={source} controls playsInline width="640" style={{ maxWidth: "100%" }} />}
      <p role="status">{message}</p>
      <details><summary>查看或编辑 VAST XML</summary>
      <label>VAST XML
        <textarea value={xml} onChange={e => { setXML(e.target.value); setSource(""); setMessage(""); }} />
      </label>
      <button type="button" onClick={preview}>加载视频预览</button>
      <button type="button" onClick={() => { setXML(demoVAST); setSource(demoURL); setMessage("本地示例已恢复。"); }}>恢复示例</button>
      </details>
    </details>
  );
}
