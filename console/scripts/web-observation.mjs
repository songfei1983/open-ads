import { nativeTab } from './native-tab.mjs'
// Only the qualitylive runner supplies sealed, disposable events over stdin.
import { chromium } from 'playwright'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const { origin, parent, tokens } = JSON.parse(readFileSync(0, 'utf8'))
const script = readFileSync(new URL('../../ssp/internal/ssp/render/viewability.js', import.meta.url), 'utf8')
const browser = await chromium.launch({channel: process.platform === 'darwin' ? 'chrome' : undefined})
const cases = [
  ['real49','not_viewable'], ['real50','viewable'],
  ['short','not_viewable'], ['exact','viewable'], ['interrupted','viewable'],
  ['hidden','unmeasurable','hidden'], ['resume','viewable'],
  ['noapi','unmeasurable','observer_unavailable'], ['cross','unmeasurable','cross_origin'],
  ['large','unmeasurable','unsupported_size']
]

async function controlled(page, name) {
  await page.clock.install({time:new Date('2026-01-01T00:00:00Z')})
  await page.clock.pauseAt(new Date('2026-01-01T00:00:01Z'))
  await page.evaluate(hidden => {
    window.hide = value => {
      Object.defineProperty(document,'hidden',{configurable:true,value})
      document.dispatchEvent(new Event('visibilitychange'))
    }
    window.hide(hidden)
    window.IntersectionObserver = class {
      constructor(cb) { this.cb=cb }
      observe() { window.ratio = value => this.cb([{time:performance.now(), isIntersecting:value>0,
        intersectionRatio:value,boundingClientRect:{width:300,height:250}}]) }
      disconnect() { window.ratio=undefined }
      takeRecords() { return [] }
    }
  },name==='hidden')
}

async function advance(page,name) {
  const ratio = value => page.evaluate(v => window.ratio(v),value)
  if(name==='hidden') return page.clock.runFor(5001)
  await ratio(0.5)
  if(name==='interrupted'||name==='resume') {
    await page.clock.runFor(600)
    if(name==='resume'){
      await page.evaluate(()=>window.hide(true))
      await page.clock.runFor(1200)
      await page.evaluate(()=>window.hide(false))
    } else await ratio(0.49)
    await ratio(0.5)
  }
  await page.clock.runFor(999)
  assert.deepEqual(await page.evaluate(()=>window.states),['measurable'])
  if(name==='short'){ await ratio(0.49);await page.clock.runFor(4002) }
  else await page.clock.runFor(1)
}

async function run([name,want,reason='sample'],token){
  const page=await browser.newPage()
  page.setDefaultTimeout(9000)
  await page.goto(name==='cross'?parent:origin)
  const frame=name==='cross'?page.frames().find(f=>f.url().startsWith(origin+'/')):page.mainFrame()
  assert.ok(frame)
  const manual=['short','exact','interrupted','hidden','resume'].includes(name)
  if(manual) await controlled(page,name)
  await frame.evaluate(async name=>{
    const img=document.querySelector('img')
    await img.decode()
    if(name==='noapi')window.IntersectionObserver=undefined
    if(name==='large'){img.width=970;img.height=600}
    if(name==='real49')img.parentNode.style.width='147px'
    window.states=[]
    window.sent=Promise.resolve()
    window.start=performance.now()
  },name)
  const booked = page.waitForResponse(res => res.url() === origin + '/sdk/v1/impressions')
  await frame.addScriptTag({content:script+'('+JSON.stringify({event_token:token})+`,(state,reason)=>{
    window.states.push(state)
    window.elapsed=performance.now()-window.start
    window.sent=window.sent.then(async()=>{
      const res=await fetch('/observe',{method:'POST',credentials:'omit',body:JSON.stringify({
        token:${JSON.stringify(token)},state,reason
      })})
      if(res.status!==202)throw Error('sample status '+res.status)
    })
  })`})
  assert.equal((await booked).status(), 202)
  if(manual)await advance(page,name)
  await frame.waitForFunction(()=>window.states.some(x=>x!=='measurable'),null,{polling:50})
  const [states,elapsed]=await frame.evaluate(async()=>{await window.sent;return [window.states,window.elapsed]})
  assert.deepEqual(states, want==='unmeasurable'?[want]:['measurable',want])
  if(name==='real50')assert.ok(elapsed>=1000)
  if(name==='exact')assert.equal(elapsed,1000)
  if(name==='interrupted')assert.equal(elapsed,1600)
  if(name==='resume')assert.equal(elapsed,2800)
  if(name==='real49')assert.ok(elapsed>=5000)
  const statuses=await frame.evaluate(async({token,state,reason})=>{
    const post=async(path,body)=>(await fetch(path,{method:'POST',body:JSON.stringify(body)})).status
    return [await post('/observe',{token,state,reason}),await post('/observe',{token,state:state==='viewable'?'not_viewable':'viewable',reason:'sample'}),
      await post('/sdk/v1/impressions',{event_token:token})]
  },{token,state:want,reason})
  assert.deepEqual(statuses,[202,409,200])
  console.log(name,states.join('/'),Math.round(elapsed),manual?'controlled':'wall')
  await page.close()
}

try{
  assert.equal(tokens.length,cases.length+1)
  for(const [index,item] of cases.entries())await run(item,tokens[index])
  await nativeTab(origin,script,tokens.at(-1))
}finally{await browser.close()}
