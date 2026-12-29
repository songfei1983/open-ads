import { chromium } from 'playwright'
import { createInterface } from 'node:readline'
import assert from 'node:assert/strict'
const input = createInterface({input:process.stdin})[Symbol.asyncIterator]()
const [origin, a, b, pin] = JSON.parse((await input.next()).value)
const browser = await chromium.launch({channel:process.platform === 'darwin' ? 'chrome' : undefined, args:['--ignore-certificate-errors-spki-list='+pin]})
const leaks = []
async function open(ticket, name) {
  const ctx = await browser.newContext()
  const page = await ctx.newPage()
  page.setDefaultTimeout(5000)
  page.on('request', req => {
    if (!req.url().startsWith(origin+'/') || req.headers().authorization) leaks.push('request')
  })
  page.on('response', res => { if (res.headers().authorization) leaks.push('response') })
  await page.goto(origin)
  await page.locator('#ticket').fill(ticket)
  const session = page.waitForResponse(origin+'/session')
  await page.locator('#enter').click()
  const csrf = (await session).headers()['x-csrf-token']
  await page.getByText(name+' · v1',{exact:true}).waitFor()
  const [cookie] = await ctx.cookies()
  assert(cookie.httpOnly && cookie.secure && cookie.sameSite === 'Strict')
  assert.equal(await page.evaluate(()=>document.cookie),'')
  assert.equal(await page.locator('hr ~ button:disabled').count(),4)
  const direct = await page.evaluate(async token => {
    const paths = ['/orders','/bids','/export','/organization','/admin/v1','/publish?tenant=other']
    return Promise.all(paths.map(async path => (await fetch(path,{method:'POST',headers:{'X-CSRF-Token':token}})).status))
  },csrf)
  assert.deepEqual(direct,[404,404,404,404,404,404])
  const reads = await page.evaluate(async () => Promise.all(
    ['/orders','/bids','/export?tenant=other','/admin/v2/orders','/admin/v2/bids','/admin/v2/export'].map(async path => {
      const response = await fetch(path)
      return [response.status, (await response.text()).length]
    })
  ))
  // The TLS workspace rejects query strings before matching its static allowlist.
  assert.deepEqual(reads,[[404,0],[404,0],[403,0],[404,0],[404,0],[404,0]])
  assert.equal(await page.evaluate(async()=> (await fetch('/publish',{method:'POST'})).status),403)
  assert.equal(await page.evaluate(async()=> (await fetch('/admin/v2/publishers')).status),404)
  return page
}
try {
  const [first,second] = await Promise.all([open(a,'A'),open(b,'B')])
  await first.locator('#publish').click()
  await first.getByText('已进入投递队列，尚未确认生效').waitFor()
  console.log('checkpoint')
  assert.equal((await input.next()).value,'true')
  const denied = second.waitForResponse(origin+'/publish')
  await second.locator('#publish').click()
  assert.equal((await denied).status(),404)
  await second.locator('#refresh').click()
  await second.getByText('权限或服务不可用').waitFor()
  assert(await second.locator('#publish').isDisabled())
  assert.equal(await second.locator('#name').textContent(),'')
  await first.locator('#refresh').click()
  await first.getByText('A · v2',{exact:true}).waitFor()
  assert.deepEqual(leaks,[])
  console.log('verified')
} finally { await browser.close() }
