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

export function DemoVideoPlayer({ width, height }: { width: number; height: number }) {
  return (
    <div>
      <video src={demoURL} controls playsInline width={width} height={height}
        style={{ maxWidth: "100%", height: "auto" }} />
      <details><summary>查看 VAST XML</summary><pre>{demoVAST}</pre></details>
    </div>
  );
}
