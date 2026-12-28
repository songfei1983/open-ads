import { chromium } from 'playwright'
import { createInterface } from 'node:readline'
import assert from 'node:assert/strict'
const input = createInterface({input:process.stdin})[Symbol.asyncIterator]()
const [origin, owner, agent, finance, pin, image] = JSON.parse((await input.next()).value)
const browser = await chromium.launch({channel:process.platform === 'darwin' ? 'chrome' : undefined, args:['--ignore-certificate-errors-spki-list='+pin]})
const leaks = []
async function open(ticket, role) {
  const context = await browser.newContext()
  const page = await context.newPage()
  page.setDefaultTimeout(5000)
  page.on('request', req => { if (!req.url().startsWith(origin+'/') || req.headers().authorization) leaks.push('request') })
  page.on('response', res => { if (res.headers().authorization) leaks.push('response') })
  await page.goto(origin)
  await page.locator('#ticket').fill(ticket)
  const session = page.waitForResponse(origin+'/session')
  await page.locator('#enter').click()
  const csrf = (await session).headers()['x-csrf-token']
  await page.locator('#role').getByText(role).waitFor()
  const [cookie] = await context.cookies()
  assert(cookie.secure && cookie.httpOnly && cookie.sameSite==='Strict')
  const direct = await page.evaluate(async ({csrf,deny})=>{
    const paths = ['/admin/v2/advertisers/other/campaigns','/draft/create?tenant=other','/publish','/payment','/export']
    paths.push('/private/approved')
    if (deny) paths.push('/draft','/draft/create','/private/publish','/private/upload')
    return Promise.all(paths.map(async path => (await fetch(path,{method:'POST',headers:{'X-CSRF-Token':csrf,'Idempotency-Key':'a'.repeat(32)}})).status))
  },{csrf,deny:ticket===finance})
  assert(direct.every(status=>status===404))
  assert.equal(await page.evaluate(async()=> (await fetch('/draft/create',{method:'POST'})).status),403)
  assert.equal(await page.locator('#create').isVisible(),ticket!==finance)
  return page
}
async function action(page,button,status){
  const response = page.waitForResponse(origin+(button==='create'?'/draft/create':'/draft'))
  await page.locator('#'+button).click()
  const result = await response
  assert.equal(result.status(),status)
  await page.locator('#'+button+':enabled').waitFor()
  if (status>=400) { assert.equal(await page.locator('#result').textContent(),'');return }
  const id = (await result.json()).id
  assert.equal(await page.locator('#draft').inputValue(),id)
  assert.match(await page.locator('#result').textContent(),/暂停草稿/)
  return id
}
async function create(page){
  await page.locator('#start').fill('2027-01-05T12:00')
  const id = await action(page,'create',201)
  assert.equal(await action(page,'create',201),id)
  return id
}
try {
  const [a,b] = await Promise.all([open(owner,'广告主 · 本组织'),open(agent,'代理商 · 已分配广告主'),open(finance,'财务 · 无投放权限')])
  const [one,two] = await Promise.all([create(a),create(b)])
  assert.notEqual(one,two)
  await b.locator('#draft').fill(one)
  await action(b,'read',404)
  await b.locator('#draft').fill(two)
  await action(b,'read',200)
  if (image) {
    await Promise.all([a,b].map(async page=>{
      await page.locator('#image').setInputFiles({name:'fixture.png',mimeType:'image/png',buffer:Buffer.from(image,'base64')})
      await release(page,'upload','upload',201)
      await release(page,'submit','publish',404)
    }))
  }
  console.log('checkpoint')
  assert.equal((await input.next()).value,'true')
  if (image) {
    await Promise.all([a,b].map(async page=>{
      const event=await release(page,'submit','publish',202)
      assert.match(event,/^[0-9a-f]{32}$/)
      assert.equal(await release(page,'receipt','receipt',200),event)
      assert.equal(await release(page,'submit','publish',202),event)
    }))
  } else {
  await action(b,'read',503)
  await action(b,'create',503)
  await action(a,'read',200)
  }
  assert.deepEqual(leaks,[])
  console.log('verified')
} finally { await browser.close() }

async function release(page,button,path,status) {
  const [response]=await Promise.all([page.waitForResponse(origin+'/private/'+path),page.locator('#'+button).click()])
  assert.equal(response.status(),status,path+" got "+response.status()+" want "+status)
  await page.locator('#'+button+':enabled').waitFor()
  if(status>=400)return
  const data=await response.json()
  if(path==='upload')assert.equal(await page.locator('#asset').inputValue(),data.id)
  else assert((await page.locator('[role=status]').textContent()).includes(data.event_id))
  return data.event_id
}
