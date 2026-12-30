import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createInterface } from 'node:readline'
import { once } from 'node:events'

// Executed inside a disposable offline display. Only the two POSTs can cross
// the pipe. No driver, clock overrides or DevTools focus emulation.
function display() {
  const input = require('node:readline').createInterface({input:process.stdin})
  const send = data => console.log(JSON.stringify(data))
  input.once('line', html => {
    const server = require('node:http').createServer(async (req,res)=>{
      if(req.url==='/')return res.end(JSON.parse(html))
      if(req.url==='/tab')return res.end('<script>setTimeout(()=>window.close(),1300)</script>')
      if(req.url==='/favicon.ico')return res.writeHead(204).end()
      let body=''
      for await(const chunk of req)body+=chunk
      if(req.url==='/done'){
        send({trace:JSON.parse(body)})
        return res.end()
      }
      // The page serializes requests and waits for each real HTTP status.
      input.once('line', status=>res.writeHead(Number(status)).end())
      send({path:req.url,body})
    })
    server.prependListener('request',(_,res)=>res.setHeader('Content-Type','text/html'))
    server.listen(0,'127.0.0.1',()=>{
      const port=server.address().port
      require('node:child_process').exec(
        'xvfb-run -a /ms-playwright/chromium-*/chrome-linux*/chrome --no-sandbox --no-first-run --no-default-browser-check --disable-dev-shm-usage --disable-background-networking --disable-popup-blocking http://127.0.0.1:'+port+'/',
        ()=>process.exit(1))
    })
  })
  input.on('close',()=>process.exit(0))
  setTimeout(()=>process.exit(1),15000)
}

function watch(render,token){
  const trace=[]
  const mark=(name,trusted)=>trace.push([name,performance.now(),trusted])
  document.addEventListener('visibilitychange',e=>mark(document.hidden?'hidden':'visible',e.isTrusted))
  let queue=Promise.resolve()
  render({event_token:token},(state,reason)=>{
    mark(state)
    if(state==='measurable')setTimeout(()=>window.open('/tab','_blank'),600)
    queue=queue.then(async()=>{
      const post=(url,data)=>fetch(url,{method:'POST',body:JSON.stringify(data)})
      const sample={token,state,reason}
      await post('/observe',sample)
      if(state!=='measurable'){
        await post('/observe',sample)
        await post('/sdk/v1/impressions',{event_token:token})
        await post('/done',trace)
      }
    })
  })
}

export async function nativeTab(origin,script,token){
  const html=await (await fetch(origin)).text()
  const child=spawn('docker',['run','--pull=never','--rm','-i','--network','none',
    'mcr.microsoft.com/playwright:v1.66.1-noble','node','-e','('+display.toString()+')()'],
    {stdio:['pipe','pipe','inherit']})
  const exit=once(child,'close')
  const lines=createInterface({input:child.stdout})
  const codes=[]
  try{
    child.stdin.write(JSON.stringify(html+'<script>('+watch.toString()+')('+script+','+JSON.stringify(token)+')</script>')+'\n')
    for await(const line of lines){
      const {trace,path,body}=JSON.parse(line)
      if(trace){
        console.log('native Xvfb monotonic ms',JSON.stringify(trace))
        assert.deepEqual(trace.map(e=>e[0]),['measurable','hidden','visible','viewable'])
        const [start,hide,resume,end]=trace
        assert.ok(hide[2]&&resume[2])
        assert.ok(hide[1]-start[1]>=600&&hide[1]-start[1]<1000)
        assert.ok(resume[1]-hide[1]>1000&&end[1]-resume[1]>=1000)
        assert.deepEqual(codes,[202,202,202,202,200])
        return
      }
      assert.equal(path,[0,4].includes(codes.length)?'/sdk/v1/impressions':'/observe')
      const reply=await fetch(origin+path,{method:'POST',redirect:'error',body})
      codes.push(reply.status)
      child.stdin.write(reply.status+'\n')
    }
    throw Error('native tab did not complete')
  }finally{
    child.stdin.end()
    assert.equal((await exit)[0],0)
  }
}
