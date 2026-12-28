import { chromium } from 'playwright'
import { createInterface } from 'node:readline'
import assert from 'node:assert/strict'
const input = createInterface({input:process.stdin})[Symbol.asyncIterator]()
const [origin, owner, agent, finance, pin] = JSON.parse((await input.next()).value)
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
    if (deny) paths.push('/draft','/draft/create')
    return Promise.all(paths.map(async path => (await fetch(path,{method:'POST',headers:{'X-CSRF-Token':csrf}})).status))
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
  console.log('revoke')
  assert.equal((await input.next()).value,'true')
  await action(b,'read',503)
  await action(b,'create',503)
  await action(a,'read',200)
  assert.deepEqual(leaks,[])
  console.log('verified')
} finally { await browser.close() }
