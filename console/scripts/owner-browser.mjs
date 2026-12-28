import {chromium} from 'playwright'
import assert from 'node:assert/strict'
import {randomUUID} from 'node:crypto'
import {readFileSync} from 'node:fs'
const [origin,pin,...tickets] = JSON.parse(readFileSync(0,'utf8'))
const browser = await chromium.launch({channel:process.platform==='darwin'?'chrome':undefined,args:['--ignore-certificate-errors-spki-list='+pin]})
const leaks = []
const uid = n => n.toString(16).padStart(2,'0')+'000000-0000-0000-0000-000000000000'
async function login(ticket) {
  const ctx = await browser.newContext()
  const page = await ctx.newPage()
  page.setDefaultTimeout(5000)
  page.on('request',r=>{if (!r.url().startsWith(origin+'/')||r.headers().authorization) leaks.push('request')})
  page.on('response',r=>{if (r.headers().authorization) leaks.push('response')})
  await page.goto(origin)
  await page.locator('#ticket').fill(ticket)
  const session = page.waitForResponse(origin+'/session')
  await page.locator('#enter').click()
  const csrf = (await session).headers()['x-csrf-token']
  await page.locator('#workspace').waitFor()
  const [cookie]=await ctx.cookies()
  assert(cookie.secure && cookie.httpOnly && cookie.sameSite==='Strict')
  async function call(path,status,headers={},body) {
    const [code,text]=await page.evaluate(async ([path,headers,body])=>{
      const r=await fetch('/owner/'+path,{method:'POST',headers,body:JSON.stringify(body)})
      return [r.status,await r.text()]
    },[path,{'X-CSRF-Token':csrf,...headers},body])
    assert.equal(code,status,path+' returned '+code)
    return text && JSON.parse(text)
  }
  return {page,call}
}
async function create({page}){
  async function submit(button,resource) {
    const response=page.waitForResponse(origin+'/owner/'+resource+'/create')
    await page.locator('#'+button).click()
    const res=await response
    assert.equal(res.status(),201)
    const data=await res.json()
    await page.getByText('已创建 · '+data.id).waitFor()
    return data.id
  }
  await page.locator('#name').fill('shared agency')
  const organizations=await submit('create','organizations')
  await page.locator('#person').fill(uid(8))
  const memberships=await submit('add','memberships')
  return {organizations,memberships}
}
async function isolate({call},other,resource,own,foreign,version){
  const read=id=>({'X-Object-ID':id})
  const shared=resource==='organizations'?uid(4):uid(5)
  const [list,detail,item,first]=await Promise.all([
    call(resource+'/list',200),call(resource+'/detail',200,read(shared)),
    call(resource+'/detail',200,read(own)),call(resource+'/list',200,{'X-Limit':'1'})
  ])
  assert.equal(list.items.length,resource==='organizations'?2:4)
  assert(list.items.some(x=>x.id===own))
  assert(!list.items.some(x=>x.id===foreign))
  assert.equal(list.items.find(x=>x.id===shared).version,version)
  assert.equal(detail.version,version)
  if(resource==='organizations') assert.equal(detail.name,'shared')
  assert.equal(item.id,own)
  assert(first.next_cursor)
  await call(resource+'/list',200,{'X-Cursor':first.next_cursor})
  await other.call(resource+'/list',400,{'X-Cursor':first.next_cursor})
  await call(resource+'/list',403,{'X-Tenant-ID':uid(3-version)})
  await call(resource+'/detail',404,read(foreign))
}
try {
  const [a,b,proposer,approver]=await Promise.all(tickets.map(login))
  const [one,two]=await Promise.all([create(a),create(b)])
  await Promise.all(Object.keys(one).flatMap(r=>[
    isolate(a,b,r,one[r],two[r],1),isolate(b,a,r,two[r],one[r],2)
  ]))
  const body={name:'after',kind:'agency'}
  const headers={'Idempotency-Key':randomUUID()}
  const createPath='organizations/create'
  await a.call(createPath,403,{...headers,'X-Actor':uid(7)},body)
  await a.call(createPath,400,headers,{...body,actor:uid(7)})
  await a.call(createPath,403,{...headers,'X-CSRF-Token':''},body)
  const vote=(session,status)=>session.call('role-bindings/revoke',status,{'X-Object-ID':uid(12),'If-Match':'"1"'})
  await vote(proposer,202)
  await vote(proposer,409)
  await vote(approver,204)
  await Promise.all([a.call(createPath,403,headers,body),b.call(createPath,201,headers,body)])
  assert.deepEqual(leaks,[])
  console.log('verified')
} finally {await browser.close()}
